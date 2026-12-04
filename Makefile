.PHONY: frontend build test build-linux build-windows
.DEFAULT_GOAL := build

frontend:
	cd frontend && npm ci --no-audit --no-fund && npm run build

build: frontend
	go build ./...

test: frontend
	go test ./...
	go vet ./...

build-linux: frontend
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/logrelay-relay ./cmd/relay
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/logrelay-fetch-linux ./cmd/fetch
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/logrelay-push-linux ./cmd/push

build-windows:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dist/logrelay-agent.exe ./cmd/agent
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dist/logrelay-fetch.exe ./cmd/fetch
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dist/logrelay-push.exe ./cmd/push
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dist/logrelay-ui.exe ./cmd/desktop
