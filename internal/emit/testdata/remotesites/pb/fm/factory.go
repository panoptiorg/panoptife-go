package fm

// Factory makes clients.
type Factory interface{ New() FactoryMockClient }

// Real is the program's factory.
type Real struct{}

// DefaultFactory is the factory the program uses.
var DefaultFactory Factory = Real{}
