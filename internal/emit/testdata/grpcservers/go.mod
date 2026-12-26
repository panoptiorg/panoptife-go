module example.com/servers

go 1.24

require google.golang.org/grpc v1.0.0

replace google.golang.org/grpc => ../grpcstreams/grpcmod
