package handgrpc

// 使用 protoc-gen-go v1.36.11 和 protoc-gen-go-grpc v1.5.1。
//
//go:generate protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative internal/wire/hand.proto
