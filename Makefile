REPOSITORY ?= quay.io/arturshadnik/server-read-probe
TAG ?= dev
IMAGE ?= $(REPOSITORY):$(TAG)
TIMEOUT ?= 10m
ITERATIONS ?= 10
PLATFORM ?= linux/$(shell go env GOARCH)
PUSH ?= false

.PHONY: build
build: ## Build the probe binary.
	go build -o bin/server-read-probe .

.PHONY: fmt
fmt: ## Run go fmt.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet.
	go vet ./...

.PHONY: docker-build
docker-build: ## Build the image for the local platform; load it into Docker unless PUSH=true.
	docker buildx build --platform $(PLATFORM) $(if $(filter true,$(PUSH)),--push,--load) -t $(IMAGE) .

.PHONY: test
test: ## Run tests.
	go test ./...

.PHONY: reviewable
reviewable: fmt vet test ## Ensure code is ready for review.
	go mod tidy -e

.PHONY: probe
probe: ## Run one probe cycle as a Job in the current cluster, print its logs, then uninstall.
	@name=server-read-probe-$$(date +%s); \
	cleanup() { helm uninstall $$name --wait >/dev/null; }; \
	trap cleanup EXIT; trap 'exit 130' INT TERM; \
	echo "installing $$name with $(IMAGE), waiting up to $(TIMEOUT)"; \
	helm install $$name charts/server-read-probe \
		--set once=true --set fullnameOverride=$$name \
		--set image.repository=$(REPOSITORY) --set image.tag=$(TAG) \
		--set 'args[0]=--iterations=$(ITERATIONS)' \
		--wait --wait-for-jobs --timeout $(TIMEOUT) >/dev/null; \
	status=$$?; \
	kubectl logs job/$$name || true; \
	exit $$status
