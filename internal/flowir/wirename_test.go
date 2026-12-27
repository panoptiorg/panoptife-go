package flowir

import (
	"go/token"
	"go/types"
	"testing"
)

func TestWireName(t *testing.T) {
	text := types.Typ[types.String]
	for _, c := range []struct {
		name, tag string
		embedded  bool
		want      string
	}{
		{"Name", ``, false, ""},
		{"Name", `json:"name"`, false, "json:name"},
		{"Name", `json:"name,omitempty"`, false, "json:name"},
		{"Name", `json:",omitempty"`, false, ""},
		{"Name", `protobuf:"bytes,2,opt,name=name" json:"name"`, false, "pb:2"},
		// JSON leaves these fields out
		{"Token", `json:"-"`, false, "json:"},
		{"token", ``, false, "json:"},
		{"token", `json:"token"`, false, "json:"},
		// the key is "-"
		{"Token", `json:"-,"`, false, "json:-"},
		// the names in a query, a form, a path and a header
		{"Page", `form:"page,default=1"`, false, "json:page"},
		{"ID", `uri:"id"`, false, "json:id"},
		{"User", `header:"X-User" json:"user"`, false, "json:user"},
		// JSON shows the fields of an embedded struct
		{"base", ``, true, ""},
	} {
		f := types.NewField(token.NoPos, nil, c.name, text, c.embedded)
		if got := wireName(f, c.tag); got != c.want {
			t.Errorf("%s `%s`: got %q, want %q", c.name, c.tag, got, c.want)
		}
	}
}
