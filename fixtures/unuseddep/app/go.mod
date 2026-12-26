module example.com/unuseddep/app

go 1.25

require example.com/unuseddep/lib v0.0.0

replace example.com/unuseddep/lib => ../lib
