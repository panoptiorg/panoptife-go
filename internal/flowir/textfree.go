package flowir

import "go/types"

// textFree reports whether no value of t can hold text: no string, no byte or
// rune sequence, no interface (its dynamic value is unknown), no function and
// no pointer of unknown target, also through named types, pointers, structs
// (exported and unexported fields, embedded ones included), arrays, slices,
// maps and channels. Numbers and bools are text-free; so are named types and
// structs made only of them (a decimal, a date, a protobuf enum). A byte array
// holds text (a UUID is 16 bytes of it), and so do []byte and []rune.
//
// A type met again on the current walk path counts as text-free there, so a
// recursive type is decided by its other parts. An uninstantiated type
// parameter is not text-free: its argument is not known.
func textFree(t types.Type) bool {
	return textFreeOn(t, map[types.Type]bool{})
}

func textFreeOn(t types.Type, path map[types.Type]bool) bool {
	if t == nil {
		return false
	}
	if path[t] {
		return true
	}
	path[t] = true
	defer delete(path, t)
	switch u := t.(type) {
	case *types.Basic:
		info := u.Info()
		if info&types.IsString != 0 {
			return false
		}
		if u.Kind() == types.UnsafePointer || u.Kind() == types.Invalid || u.Kind() == types.UntypedNil {
			return false
		}
		return info&(types.IsNumeric|types.IsBoolean) != 0
	case *types.Named:
		return textFreeOn(u.Underlying(), path)
	case *types.Alias:
		return textFreeOn(types.Unalias(u), path)
	case *types.Pointer:
		return textFreeOn(u.Elem(), path)
	case *types.Array:
		if isByte(u.Elem()) {
			return false
		}
		return textFreeOn(u.Elem(), path)
	case *types.Slice:
		if isByte(u.Elem()) || isRune(u.Elem()) {
			return false
		}
		return textFreeOn(u.Elem(), path)
	case *types.Map:
		return textFreeOn(u.Key(), path) && textFreeOn(u.Elem(), path)
	case *types.Chan:
		return textFreeOn(u.Elem(), path)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if !textFreeOn(u.Field(i).Type(), path) {
				return false
			}
		}
		return true
	default:
		// interface, signature, type parameter, tuple
		return false
	}
}

func isByte(t types.Type) bool {
	b, ok := types.Unalias(t).Underlying().(*types.Basic)
	return ok && (b.Kind() == types.Byte || b.Kind() == types.Uint8)
}

func isRune(t types.Type) bool {
	b, ok := types.Unalias(t).Underlying().(*types.Basic)
	// rune is int32 by kind; only its name tells a []rune (text) from an []int32
	return ok && b.Name() == "rune"
}

// isCharacter: t is byte or rune itself. Such a value is one character of a
// text. A type of the program that is made of it (`type Color uint8`) is a
// number, and so is an int32.
func isCharacter(t types.Type) bool {
	if t == nil {
		return false
	}
	b, ok := types.Unalias(t).(*types.Basic)
	return ok && (isByte(b) || isRune(b))
}

// holdsCharacters: t is a character, an array of runes, or a pointer to one of
// them. `append(text, c)` makes such an array for c.
func holdsCharacters(t types.Type) bool {
	if t == nil {
		return false
	}
	switch u := types.Unalias(t).(type) {
	case *types.Pointer:
		return holdsCharacters(u.Elem())
	case *types.Array:
		return isRune(u.Elem())
	}
	return isCharacter(t)
}
