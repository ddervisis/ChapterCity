.PHONY: help dev down generate assets lint test build migrate-diff docker-build screenshots
.DEFAULT_GOAL := help

export DEV_UID := $(shell id -u)
export DEV_GID := $(shell id -g)

DC := docker compose
DEV_RUN := $(DC) run --rm dev

GEN_CMD := if [ -f ent/generate.go ]; then go generate ./ent; fi && templ generate
ASSETS_CMD := tailwindcss -i assets/styles/site.css -o static/site.css --minify

help:
	@echo "Targets: dev, down, generate, assets, lint, test, build, migrate-diff NAME=<slug>, docker-build, screenshots"

dev:
	$(DC) up --build

down:
	$(DC) down

generate:
	$(DEV_RUN) sh -c "$(GEN_CMD)"

assets:
	$(DEV_RUN) sh -c "$(ASSETS_CMD)"

lint:
	$(DEV_RUN) sh -c "$(GEN_CMD) && $(ASSETS_CMD) && go mod tidy -diff && test -z \"\$$(gofmt -l cmd ent internal migrations scripts static web/templates/view)\" && go vet ./... && golangci-lint run ./... && govulncheck ./..."

test:
	$(DEV_RUN) sh -c "$(GEN_CMD) && $(ASSETS_CMD) && go test -tags nodynamic -race -shuffle=on -count=1 ./..."

build:
	$(DEV_RUN) sh -c "$(GEN_CMD) && $(ASSETS_CMD) && CGO_ENABLED=0 go build -tags nodynamic -buildvcs=false -o ./bin/chaptercity ./cmd/chaptercity"

migrate-diff:
	@test -n "$(NAME)" || (echo "Usage: make migrate-diff NAME=<migration_name>" && exit 1)
	$(DEV_RUN) atlas migrate diff "$(NAME)" --dir "file://migrations?format=goose" --to "ent://ent/schema" --dev-url "sqlite://file?mode=memory"

docker-build:
	docker build -f deploy/docker/Dockerfile -t chaptercity:local .

screenshots:
	$(DC) up -d browser
	$(DEV_RUN) sh -c "$(GEN_CMD) && $(ASSETS_CMD) && go run -tags nodynamic ./scripts/screenshots"
