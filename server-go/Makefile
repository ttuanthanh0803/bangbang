.PHONY: build test race vet lint check clean sqlc migrate-up migrate-down

BINARY := bangbang-server
DATABASE_URL ?= $(if $(BB_DATABASE_URL),$(BB_DATABASE_URL),postgres://postgres:postgres@127.0.0.1:5432/bangbang?sslmode=disable)

build:
	go build -o $(BINARY) ./cmd/bangbang-server

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

lint:
	golangci-lint run ./...

check: vet race lint

sqlc:
	sqlc generate

migrate-up:
	goose -dir migrations postgres "$(DATABASE_URL)" up

migrate-down:
	goose -dir migrations postgres "$(DATABASE_URL)" down

clean:
	rm -f $(BINARY)
