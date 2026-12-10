.PHONY: build run test vet clean proto ios-proto proto-compat secret-scan hooks image image-test

# Regeneriert die Go-Artefakte aus dem Protobuf-Kontrakt (braucht protoc + protoc-gen-go + protoc-gen-go-grpc)
proto:
	PATH="$$PATH:$$HOME/go/bin" protoc \
		--go_out=. --go_opt=module=github.com/kubemobadmin/kube-pulse \
		--go-grpc_out=. --go-grpc_opt=module=github.com/kubemobadmin/kube-pulse \
		proto/kubepulse/v1/pulse.proto proto/kubepulse/v1/enroll.proto

# Regeneriert den Swift-Code der iOS-App (KubePulseKit) aus demselben Kontrakt
ios-proto:
	$(MAKE) -C apps/ios proto

# Prüft, dass der Kontrakt nicht ohne Stufenerhöhung bricht (buf breaking, gepinnt). REF ist der Vergleichsstand.
REF ?= origin/main
proto-compat:
	scripts/proto-compat.sh "$(REF)"

# Geheimnis-Scan über die ganze Historie (gitleaks, gepinnt, geschwärzt).
secret-scan:
	scripts/secret-scan.sh

# Commit-Haken einschalten: blockiert Commits mit Geheimnissen (einmal je Klon).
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

# Baut das Agent-Image für die lokale Plattform
image:
	docker build -t $(IMAGE) .

# Prüft das Image: nonroot, kein Start ohne Konfiguration, keine Shell
image-test: image
	hack/test-image.sh $(IMAGE)
