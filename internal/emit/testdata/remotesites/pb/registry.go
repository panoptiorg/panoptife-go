package pb

// Registry holds values that init functions register.
var Registry []any

// Register keeps v and reports true.
func Register(v any) bool {
	Registry = append(Registry, v)
	return true
}
