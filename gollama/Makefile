.PHONY: run run-web run-cli build clean

run:
	go run . -mode both -addr :8081 -llama-url http://127.0.0.1:8080

run-web:
	go run . -mode web -addr :8081 -llama-url http://127.0.0.1:8080

run-cli:
	go run . -mode cli -llama-url http://127.0.0.1:8080

build:
	go build -trimpath -ldflags="-s -w" -o bin/gollama .

clean:
	rm -rf bin
