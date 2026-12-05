.PHONY: build run test vet clean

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
