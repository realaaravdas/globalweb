FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /constella ./cmd/constella

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /constella /constella
EXPOSE 8080
ENV CONSTELLA_ADDR=:8080
ENTRYPOINT ["/constella"]
