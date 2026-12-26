.PHONY: build run test vet clean proto ios-proto proto-compat secret-scan hooks image image-test

# Regenerates the Go artifacts from the protobuf contract (needs protoc + protoc-gen-go + protoc-gen-go-grpc)
proto:
	PATH="$$PATH:$$HOME/go/bin" protoc \
		--go_out=. --go_opt=module=github.com/kubemobadmin/kube-pulse \
		--go-grpc_out=. --go-grpc_opt=module=github.com/kubemobadmin/kube-pulse \
		proto/kubepulse/v1/pulse.proto proto/kubepulse/v1/enroll.proto

# Regenerates the Swift code of the iOS app (KubePulseKit) from the same contract
ios-proto:
	$(MAKE) -C apps/ios proto

# Checks that the contract does not break without a level bump (buf breaking, pinned). REF is the revision to compare with.
REF ?= origin/main
proto-compat:
	scripts/proto-compat.sh "$(REF)"

# Secret scan over the whole history (gitleaks, pinned, redacted).
secret-scan:
	scripts/secret-scan.sh

# Turn on the commit hook: blocks commits that contain secrets (once per clone).
hooks:
	git config core.hooksPath .githooks

build:
	go build -o bin/kube-pulse-agent ./cmd/agent

run: build
	./bin/kube-pulse-agent

test:
	go test ./...

vet:
	go vet ./...

clean:
	rm -rf bin

IMAGE ?= kube-pulse:dev

# Builds the agent image for the local platform
image:
	docker build -t $(IMAGE) .

# Checks the image: nonroot, no start without configuration, no shell
image-test: image
	hack/test-image.sh $(IMAGE)
