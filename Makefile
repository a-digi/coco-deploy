BINARY ?= bin/coco-deploy

# System and processor of the executables for a release.
PLATFORMS = darwin-arm64 darwin-amd64 linux-arm64 linux-amd64

# Without this, Go itself reads version data from the repository while it builds.
export GOFLAGS = -buildvcs=false

.PHONY: build release test vet fmt clean

build:
	go build -o $(BINARY) ./cmd/coco-deploy

# The files to attach to a release on GitHub. The same code and Go version give the same checksums.
release: test vet
	rm -rf release
	mkdir release
	@set -e; for platform in $(PLATFORMS); do \
		echo "Building coco-deploy-$$platform"; \
		CGO_ENABLED=0 GOOS=$${platform%-*} GOARCH=$${platform#*-} \
			go build -trimpath -ldflags="-s -w" -o release/coco-deploy-$$platform ./cmd/coco-deploy; \
	done
	cd release && shasum -a 256 coco-deploy-* > checksums.txt

test:
	go test ./...

vet:
	go vet ./...

fmt:
	go fmt ./...

clean:
	rm -rf bin/ release/
