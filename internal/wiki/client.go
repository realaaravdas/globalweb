package wiki

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"wikinova/internal/ratelimit"
)

const (
	maxBodyBytes    = 16 << 20 // 16 MiB: the largest article parse responses are ~2 MiB
	maxQueryTitles  = 50
	defaultAttempts = 6
)

// Client is a rate-limited client for the Wikimedia Action API.
type Client struct {
	http    *http.Client
	limiter *ratelimit.Limiter
	ua      string
	calls   atomic.Int64
	// inflight bounds concurrent upstream requests; cooldown (unix nanos) is a
	// shared pause set when Wikimedia answers 429/5xx so all callers back off.
	inflight chan struct{}
	cooldown atomic.Int64
	// baseURL is overridden in tests.
	baseURL func(lang string) string
}

// NewClient builds a client honouring rps (with the given burst) and a
// per-request timeout.
func NewClient(ua string, rps float64, burst int, timeout time.Duration) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 16
	transport.IdleConnTimeout = 90 * time.Second
	return &Client{
		http:     &http.Client{Timeout: timeout, Transport: transport},
		limiter:  ratelimit.New(rps, burst),
		ua:       ua,
		inflight: make(chan struct{}, 3),
		baseURL:  func(lang string) string { return "https://" + lang + ".wikipedia.org/w/api.php" },
	}
}

// Calls reports how many upstream HTTP requests were issued.
func (c *Client) Calls() int64 { return c.calls.Load() }

// apiErrorer is implemented by every response type.
type apiErrorer interface{ apiError() *APIError }

// continueMap accepts both the formatversion=2 object form and the legacy
// string form of the "continue" field.
type continueMap map[string]string

func (m *continueMap) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		*m = continueMap{"continue": str}
		return nil
	}
	// Values may be strings or numbers (e.g. sroffset).
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := make(continueMap, len(raw))
	for k, v := range raw {
		var str string
		if json.Unmarshal(v, &str) == nil {
			out[k] = str
		} else {
			out[k] = strings.Trim(string(v), `"`)
		}
	}
	*m = out
	return nil
}

// call performs one logical request: rate limiting, retries with backoff on
// transient failures, gzip decoding and API error mapping.
func (c *Client) call(ctx context.Context, lang string, params url.Values, out apiErrorer) error {
	if !ValidLang(lang) {
		return ErrBadRequest("invalid language code")
	}
	params.Set("format", "json")
	params.Set("formatversion", "2")
	if runtime.GOOS == "js" {
		params.Set("origin", "*") // anonymous CORS when running in a browser
	}
	endpoint := c.baseURL(lang) + "?" + params.Encode()

	var lastErr error
	for attempt := 0; attempt < defaultAttempts; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(150+rand.Int64N(150)) * time.Millisecond << (attempt - 1)
			if retryAfter, ok := retryAfterOf(lastErr); ok && retryAfter > backoff {
				backoff = retryAfter
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
		}
		if err := c.waitCooldown(ctx); err != nil {
			return err
		}
		if err := c.limiter.Wait(ctx); err != nil {
			return err
		}
		select {
		case c.inflight <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		c.calls.Add(1)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return ErrBadRequest("invalid request")
		}
		// A browser manages these itself, and custom values would force a
		// CORS preflight.
		if runtime.GOOS != "js" {
			req.Header.Set("User-Agent", c.ua)
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Accept-Encoding", "gzip")
		}

		resp, err := c.http.Do(req)
		if err != nil {
			<-c.inflight
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lastErr = &retryableError{err: fmt.Errorf("wikimedia unreachable: %w", err)}
			continue
		}
		body, readErr := readBody(resp)
		resp.Body.Close()
		<-c.inflight

		switch {
		case readErr != nil:
			lastErr = &retryableError{err: readErr}
		case resp.StatusCode == http.StatusOK:
			if err := json.Unmarshal(body, out); err != nil {
				return ErrUpstream("unexpected response from wikimedia: " + err.Error())
			}
			if ae := out.apiError(); ae != nil {
				return ae.toError()
			}
			return nil
		case resp.StatusCode == http.StatusNotFound:
			return ErrNotFound
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			lastErr = &retryableError{
				err:        fmt.Errorf("wikimedia returned http %d", resp.StatusCode),
				retryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
			}
			c.setCooldown(attempt, lastErr)
		default:
			return ErrUpstream(fmt.Sprintf("wikimedia returned http %d", resp.StatusCode))
		}
	}
	if re, ok := lastErr.(*retryableError); ok {
		return ErrUpstream(re.err.Error())
	}
	return lastErr
}

type retryableError struct {
	err        error
	retryAfter time.Duration
}

func (e *retryableError) Error() string { return e.err.Error() }
func (e *retryableError) Unwrap() error { return e.err }

func retryAfterOf(err error) (time.Duration, bool) {
	var re *retryableError
	if errors.As(err, &re) && re.retryAfter > 0 {
		return re.retryAfter, true
	}
	return 0, false
}

func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		return min(time.Duration(secs)*time.Second, 8*time.Second)
	}
	if t, err := http.ParseTime(v); err == nil {
		return min(time.Until(t), 8*time.Second)
	}
	return 0
}

func readBody(resp *http.Response) ([]byte, error) {
	var r io.Reader = resp.Body
	if resp.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		r = gz
	}
	body, err := io.ReadAll(io.LimitReader(r, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	if len(body) >= maxBodyBytes {
		return nil, errors.New("response too large")
	}
	// MediaWiki always returns UTF-8; strip any stray byte-order mark.
	return bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF}), nil
}

// apiPage is a page object of the Action API (formatversion=2).
type apiPage struct {
	PageID      int64             `json:"pageid"`
	NS          int               `json:"ns"`
	Title       string            `json:"title"`
	Missing     bool              `json:"missing"`
	Invalid     bool              `json:"invalid"`
	Redirect    bool              `json:"redirect"`
	Extract     string            `json:"extract"`
	Thumbnail   *apiThumb         `json:"thumbnail"`
	Description string            `json:"description"`
	PageProps   map[string]string `json:"pageprops"`
	Length      int64             `json:"length"`
	PageViews   map[string]int64  `json:"pageviews"`
	LangLinks   int64             `json:"langlinkscount"`
	Links       []apiLink         `json:"links"`
	ExtLinks    extLinks          `json:"extlinks"`
	Categories  []apiCategory     `json:"categories"`
}

type apiThumb struct {
	Source string `json:"source"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type apiLink struct {
	NS     int    `json:"ns"`
	Title  string `json:"title"`
	Exists bool   `json:"exists"`
}

type apiQuery struct {
	Pages      []apiPage      `json:"pages"`
	Redirects  []apiTitleMap  `json:"redirects"`
	Normalized []apiTitleMap  `json:"normalized"`
	Search     []apiSearchHit `json:"search"`
	SearchInfo struct {
		TotalHits  int64  `json:"totalhits"`
		Suggestion string `json:"suggestion"`
	} `json:"searchinfo"`
	Backlinks []apiLink `json:"backlinks"`
	Random    []apiLink `json:"random"`
}

type apiTitleMap struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type apiSearchHit struct {
	Title     string `json:"title"`
	PageID    int64  `json:"pageid"`
	Snippet   string `json:"snippet"`
	WordCount int64  `json:"wordcount"`
	Index     int    `json:"index"`
}

type apiQueryResponse struct {
	Error         *APIError   `json:"error"`
	BatchComplete bool        `json:"batchcomplete"`
	Continue      continueMap `json:"continue"`
	Query         apiQuery    `json:"query"`
}

func (r *apiQueryResponse) apiError() *APIError { return r.Error }

// query runs action=query and transparently follows continuation, invoking
// onPage for every partial response. It stops after maxRequests to bound the
// work a single call may trigger.
func (c *Client) query(ctx context.Context, lang string, params url.Values, maxRequests int, onPage func(*apiQuery) error) error {
	p := url.Values{}
	for k, vs := range params {
		p[k] = append([]string(nil), vs...)
	}
	p.Set("action", "query")
	for i := 0; i < maxRequests; i++ {
		var resp apiQueryResponse
		if err := c.call(ctx, lang, p, &resp); err != nil {
			return err
		}
		if err := onPage(&resp.Query); err != nil {
			return err
		}
		if resp.BatchComplete || len(resp.Continue) == 0 {
			return nil
		}
		for k, v := range resp.Continue {
			p.Set(k, v)
		}
	}
	return nil
}

// apiParse is action=parse output.
type apiParse struct {
	Title         string        `json:"title"`
	PageID        int64         `json:"pageid"`
	Text          string        `json:"text"`
	ExternalLinks []string      `json:"externallinks"`
	Categories    []apiCategory `json:"categories"`
	DisplayTitle  string        `json:"displaytitle"`
	RevID         int64         `json:"revid"`
	Subtitle      string        `json:"subtitle"`
	Redirects     []apiTitleMap `json:"redirects"`
	TOCData       *struct {
		Sections []struct {
			TOCLevel      int    `json:"tocLevel"`
			Line          string `json:"line"`
			Number        string `json:"number"`
			Index         string `json:"index"`
			Anchor        string `json:"anchor"`
			Hidden        bool   `json:"hidden"`
			CodepointOffs int    `json:"codepointOffset"`
		} `json:"sections"`
	} `json:"tocdata"`
}

type apiCategory struct {
	Category string `json:"category"`
	SortKey  string `json:"sortkey"`
	Hidden   bool   `json:"hidden"`
}

type apiParseResponse struct {
	Error *APIError `json:"error"`
	Parse apiParse  `json:"parse"`
}

func (r *apiParseResponse) apiError() *APIError { return r.Error }

// parse runs one action=parse request.
func (c *Client) parse(ctx context.Context, lang string, params url.Values) (*apiParse, error) {
	params.Set("action", "parse")
	var resp apiParseResponse
	if err := c.call(ctx, lang, params, &resp); err != nil {
		return nil, err
	}
	return &resp.Parse, nil
}

// ValidLang is re-exported here so the wiki package is self-contained for
// callers that only import it.
func ValidLang(lang string) bool {
	if len(lang) < 2 || len(lang) > 16 {
		return false
	}
	for i, r := range lang {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9' && i > 0:
		case r == '-' && i > 0 && i < len(lang)-1:
		default:
			return false
		}
	}
	return !strings.Contains(lang, "--")
}

// chunk splits titles into API-sized batches.
func chunk(titles []string, size int) [][]string {
	var out [][]string
	for len(titles) > size {
		out = append(out, titles[:size])
		titles = titles[size:]
	}
	if len(titles) > 0 {
		out = append(out, titles)
	}
	return out
}

// extLinks decodes the extlinks property, which formatversion=2 returns as
// objects ({"url": ...}) while older output used plain strings.
type extLinks []string

func (e *extLinks) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		var s string
		if json.Unmarshal(r, &s) == nil {
			out = append(out, s)
			continue
		}
		var o struct {
			URL  string `json:"url"`
			Star string `json:"*"`
		}
		if err := json.Unmarshal(r, &o); err != nil {
			return err
		}
		if o.URL == "" {
			o.URL = o.Star
		}
		out = append(out, o.URL)
	}
	*e = out
	return nil
}

// setCooldown pauses every caller after a throttling response: the server's
// Retry-After if given, otherwise an exponential delay.
func (c *Client) setCooldown(attempt int, err error) {
	d := time.Duration(1500*(1<<attempt)) * time.Millisecond
	if ra, ok := retryAfterOf(err); ok {
		d = ra
	}
	d = min(d, 30*time.Second)
	until := time.Now().Add(d).UnixNano()
	for {
		cur := c.cooldown.Load()
		if cur >= until || c.cooldown.CompareAndSwap(cur, until) {
			return
		}
	}
}

func (c *Client) waitCooldown(ctx context.Context) error {
	for {
		wait := time.Until(time.Unix(0, c.cooldown.Load()))
		if wait <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}
