module example.com/remoteinproc

go 1.22

require google.golang.org/grpc v1.0.0

replace google.golang.org/grpc => ./grpcmod
