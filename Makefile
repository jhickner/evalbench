evalbench: web/dist/index.html go.mod go.sum $(wildcard cmd/evalbench/*.go internal/*/*.go web/*.go)
	go build -o evalbench ./cmd/evalbench

windows: evalbench.exe

evalbench.exe: web/dist/index.html go.mod go.sum $(wildcard cmd/evalbench/*.go internal/*/*.go web/*.go)
	GOOS=windows GOARCH=amd64 go build -o evalbench.exe ./cmd/evalbench

web/dist/index.html: $(wildcard web/src/* web/public/*) web/index.html web/package.json
	cd web && npm install && npm run build

.PHONY: windows
