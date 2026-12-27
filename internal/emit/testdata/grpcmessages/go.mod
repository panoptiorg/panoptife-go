module example.com/gate

go 1.24

require (
	example.com/api v1.0.0
	google.golang.org/grpc v1.0.0
)

replace example.com/api => ./api

replace google.golang.org/grpc => ../grpcstreams/grpcmod
