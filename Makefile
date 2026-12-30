ROLE := slot-manager
.PHONY: build test test-unit test-standalone-layout
build:
	go build -o bin/cofiswarm-slot-manager ./cmd/cofiswarm-slot-manager
test: test-unit test-standalone-layout
test-unit:
	go test ./...
test-standalone-layout: build
	./test/scripts/assert-layout.sh $(ROLE)
