// Command inject adds the Content-Security-Policy and the request shim to the
// static build's index.html.
package main

import (
	"crypto/sha256"
	"encoding/base64"
	"log"
	"os"
	"regexp"
	"strings"
)

func main() {
	path := os.Args[1]
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	// Browsers hash the script with normalised line endings.
	html := strings.ReplaceAll(string(b), "\r\n", "\n")
	m := regexp.MustCompile(`(?s)<script type="importmap">(.*?)</script>`).FindStringSubmatch(html)
	if m == nil {
		log.Fatal("import map not found")
	}
	sum := sha256.Sum256([]byte(m[1]))
	csp := "default-src 'self'; script-src 'self' 'wasm-unsafe-eval' https://static.cloudflareinsights.com 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
		"'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https://*.wikimedia.org; connect-src 'self' https://*.wikipedia.org https://cloudflareinsights.com; object-src 'none'; base-uri 'self'"
	const anchor = `<meta charset="utf-8">`
	if !strings.Contains(html, anchor) {
		log.Fatal("charset meta not found")
	}
	html = strings.Replace(html, anchor, anchor+"\n<meta http-equiv=\"Content-Security-Policy\" content=\""+csp+"\">\n<script src=\"/shim.js\"></script>", 1)
	if err := os.WriteFile(path, []byte(html), 0o644); err != nil {
		log.Fatal(err)
	}
}
