module example.com/servers

go 1.24

require (
	github.com/grpc-ecosystem/grpc-gateway/v2 v2.0.0
	google.golang.org/grpc v1.0.0
)

replace (
	github.com/grpc-ecosystem/grpc-gateway/v2 => ../gatewaymod
	google.golang.org/grpc => ../grpcstreams/grpcmod
)
