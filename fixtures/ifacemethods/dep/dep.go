// Package dep stands for a dependency: it is out of the scope that the test
// loads.
package dep

// Sqlizer builds a query: its text and its bound arguments.
type Sqlizer interface {
	ToSql() (string, []interface{}, error)
}
