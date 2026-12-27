module example.com/pbdep/app

go 1.25

require example.com/pbdep/lib v0.0.0

require google.golang.org/protobuf v1.36.5 // indirect

replace example.com/pbdep/lib => ../lib
