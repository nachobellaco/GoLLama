.PHONY: run build clean

run:
	go run .

build:
	go build -trimpath -ldflags="-s -w" -o bin/gollama .

clean:
	rm -rf bin
