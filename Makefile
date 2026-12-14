# Tollgate. Run from Git Bash, WSL, macOS or Linux.
# Needs: Docker, Go, .NET 10 SDK, Python 3.11+, Node 20+, buf. Run `make doctor` to check.

SHELL := bash
.DEFAULT_GOAL := help

COMPOSE := docker compose --env-file .env -f deploy/compose/docker-compose.yml
DOTNET_TESTS := services/policy-api/tests services/rollout-controller/tests sdks/dotnet/tests
PY_PROJECTS := services/classifier services/insights-ranker sdks/python
PY ?= python

# The database tests connect as a plain role, never a superuser. `make up` creates it.
# They fail, not skip, when the database is down, so a green make test means they ran.
export TG_TEST_DATABASE ?= Host=127.0.0.1;Port=5433;Database=tollgate_test;Username=tg_test;Password=tg_test_pw

.PHONY: up-scale demo demo-rollback e2e-lite help doctor up down test lint e2e bench test-go test-dotnet test-python test-web lint-go lint-dotnet lint-python lint-proto lint-web

help: ## Show targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | sed 's/:.*## /\t/' | column -t -s "$$(printf '\t')"

doctor: ## Check that the tools Tollgate needs are installed
	@ok=1; for t in docker go dotnet $(PY) node npm buf; do \
	  if command -v $$t >/dev/null 2>&1; then printf '  ok       %s\n' $$t; \
	  else printf '  MISSING  %s\n' $$t; ok=0; fi; done; \
	[ $$ok = 1 ] || { echo 'Install the missing tools, then run make doctor again.'; exit 1; }

up: ## Start Lite mode: Postgres, compiler, policy-api, relay and the demo toolbox
	@sh scripts/init-env.sh
	$(COMPOSE) up -d --build --wait

up-scale: ## Start Scale mode on one machine: Lite plus Redpanda, ClickHouse, Valkey and the decision sink
	@sh scripts/init-env.sh
	$(COMPOSE) -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.scale.yml up -d --build --wait

demo: ## Set up the demo: apply the example rules, publish them, make an SDK key, start the gateway (needs make up)
	@sh scripts/demo.sh

demo-rollback: ## Show a mistaken rule change being caught and undone (needs make up and make demo)
	@sh scripts/demo-rollback.sh

down: ## Stop and remove everything, including data
	$(COMPOSE) --profile gateway --profile tools down -v --remove-orphans

test: test-dotnet test-go test-python test-web ## Unit, conformance and component tests (run make up first; the .NET tests create the schema the relay tests use)
	@echo 'All tests passed.'

test-go:
	go test ./...

test-dotnet:
	@for d in $(DOTNET_TESTS); do echo "dotnet test $$d"; dotnet test $$d --nologo -v q || exit 1; done

test-python:
	@for d in $(PY_PROJECTS); do echo "pytest $$d"; (cd $$d && $(PY) -m pytest -q) || exit 1; done

test-web:
	@cd web && ( [ -d node_modules ] || npm ci ) && npm test

train-classifier: ## Train the prompt injection classifier into services/classifier/models
	cd services/classifier && $(PY) -m tollgate_classifier.train --out models --version v1

train-ranker: ## Train the Change Insights ranker on the fault-injection lab
	cd services/insights-ranker && $(PY) -m tollgate_ranker.rank --out models/ranker

lint: lint-go lint-dotnet lint-python lint-proto lint-web ## All linters and buf lint
	@echo 'Lint clean.'

lint-go:
	@out=$$(gofmt -l cli sdks services 2>/dev/null); [ -z "$$out" ] || { echo "gofmt needed: $$out"; exit 1; }
	go vet ./...

lint-dotnet:
	@for d in $(DOTNET_TESTS); do dotnet build $$d --nologo -v q || exit 1; done

lint-python:
	$(PY) -m ruff check $(PY_PROJECTS)

lint-proto:
	cd proto && buf lint

lint-web:
	@cd web && ( [ -d node_modules ] || npm ci ) && npm run typecheck

e2e-lite: ## Run the whole Lite stack as real processes and check the Phase 1 promise (needs make up)
	dotnet build services/policy-api/src --nologo -v q
	go test -tags e2e -count=1 -timeout 300s -v ./e2e/

e2e: ## Full flow on kind (arrives in Phase 3)
	@echo 'TODO(phase-3): e2e runs on kind once Helm exists. Nothing to run yet.'

bench: ## Load tests, writes to bench/results/ (arrives in Phase 3)
	@echo 'TODO(phase-3): bench needs the relay and swarm. Nothing to run yet.'
