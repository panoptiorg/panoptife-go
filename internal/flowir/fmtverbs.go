package flowir

import (
	"go/constant"
	"go/types"
	"unicode/utf8"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// formatDerives finds, in fn, the stores of variadic elements that a
// printf-like call prints with no content: the element is printed only by %T
// (its type name), or only by %p and its static type is a pointer, a map, a
// channel, a function, a slice or an unsafe.Pointer (its address; %p of
// another type prints the value). The call must pass a constant format, and
// the variadic list must be the one the compiler builds for the call. A
// format the parse does not read exactly gives nothing.
func formatDerives(fn *ssa.Function, printf map[*types.Func]int) map[*ssa.Store]fpb.DeriveHow {
	var out map[*ssa.Store]fpb.DeriveHow
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			c, ok := in.(ssa.CallInstruction)
			if !ok {
				continue
			}
			com := c.Common()
			callee := com.StaticCallee()
			if callee == nil || len(com.Args) == 0 {
				continue
			}
			obj, ok := callee.Object().(*types.Func)
			if !ok {
				continue
			}
			k, ok := printf[obj.Origin()]
			if !ok {
				continue
			}
			// a method called directly, or through a method expression (a
			// thunk with no receiver in its signature), has the receiver as
			// its first argument; a bound method value has none
			k += len(com.Args) - obj.Type().(*types.Signature).Params().Len()
			if k < 0 {
				continue
			}
			if k >= len(com.Args)-1 {
				continue
			}
			fc, ok := com.Args[k].(*ssa.Const)
			if !ok || fc.Value == nil || fc.Value.Kind() != constant.String {
				continue
			}
			sl, ok := com.Args[len(com.Args)-1].(*ssa.Slice)
			if !ok {
				continue
			}
			arr, ok := sl.X.(*ssa.Alloc)
			if !ok || arr.Comment != "varargs" {
				continue
			}
			at, ok := arr.Type().(*types.Pointer).Elem().Underlying().(*types.Array)
			if !ok {
				continue
			}
			verbs := formatArgVerbs(constant.StringVal(fc.Value), int(at.Len()))
			for _, r := range *arr.Referrers() {
				ia, ok := r.(*ssa.IndexAddr)
				if !ok {
					continue
				}
				ic, ok := ia.Index.(*ssa.Const)
				if !ok {
					continue
				}
				i, exact := constant.Int64Val(constant.ToInt(ic.Value))
				if !exact || i < 0 || int(i) >= len(verbs) {
					continue
				}
				for _, rr := range *ia.Referrers() {
					st, ok := rr.(*ssa.Store)
					if !ok || st.Addr != ia {
						continue
					}
					if how, ok := contentFree(verbs[i], st.Val); ok {
						if out == nil {
							out = map[*ssa.Store]fpb.DeriveHow{}
						}
						out[st] = how
					}
				}
			}
		}
	}
	return out
}

// contentFree says how a value printed by verbs holds none of its content.
func contentFree(verbs []rune, v ssa.Value) (fpb.DeriveHow, bool) {
	if len(verbs) == 0 {
		return 0, false
	}
	all := func(r rune) bool {
		for _, x := range verbs {
			if x != r {
				return false
			}
		}
		return true
	}
	switch {
	case all('T'):
		return fpb.DeriveHow_DERIVE_TYPE_NAME, true
	case all('p') && addressOnly(v):
		return fpb.DeriveHow_DERIVE_ADDRESS, true
	}
	return 0, false
}

// addressOnly reports whether %p prints the address of v: the static type of
// the value put in the interface is one that %p formats as a pointer.
func addressOnly(v ssa.Value) bool {
	mi, ok := v.(*ssa.MakeInterface)
	if !ok {
		return false
	}
	switch u := mi.X.Type().Underlying().(type) {
	case *types.Pointer, *types.Map, *types.Chan, *types.Signature, *types.Slice:
		return true
	case *types.Basic:
		return u.Kind() == types.UnsafePointer
	}
	return false
}

// formatArgVerbs reads a format string as fmt's Printf does (print.go,
// doPrintf) and returns, for each of the n arguments, the verbs that print
// it: a verb that fmt gives the argument to, '*' for a width or precision
// read from it, and '!' when fmt prints it after the text as %!(EXTRA ...).
// A verb with a bad or missing argument prints no argument. It follows fmt's
// rules for explicit indexes (%[n]), for a width or precision after an index
// (BADINDEX), and for numbers above 1e6 (fmt stops reading the format).
func formatArgVerbs(format string, n int) [][]rune {
	verbs := make([][]rune, n)
	end := len(format)
	argNum, reordered := 0, false
	var goodArgNum bool
	// argNumber is fmt's pp.argNumber
	argNumber := func(i int) (newi int, found bool) {
		if i >= end || format[i] != '[' {
			return i, false
		}
		reordered = true
		index, wid, ok := parseArgNumber(format[i:])
		if ok && 0 <= index && index < n {
			argNum = index
			return i + wid, true
		}
		goodArgNum = false
		return i + wid, ok
	}
	// fromArg is fmt's intFromArg: it reads the argument as a number
	fromArg := func() {
		if argNum < n {
			verbs[argNum] = append(verbs[argNum], '*')
			argNum++
		}
	}
	for i := 0; i < end; {
		goodArgNum = true
		for i < end && format[i] != '%' {
			i++
		}
		if i >= end {
			break
		}
		i++
		for i < end {
			c := format[i]
			if c == '#' || c == '0' || c == '+' || c == '-' || c == ' ' {
				i++
				continue
			}
			break
		}
		var afterIndex, num bool
		i, afterIndex = argNumber(i)
		if i < end && format[i] == '*' {
			i++
			fromArg()
			afterIndex = false
		} else {
			_, num, i = parseNum(format, i, end)
			if afterIndex && num {
				goodArgNum = false // "%[3]2d"
			}
		}
		if i+1 < end && format[i] == '.' {
			i++
			if afterIndex {
				goodArgNum = false // "%[3].2d"
			}
			i, afterIndex = argNumber(i)
			if i < end && format[i] == '*' {
				i++
				fromArg()
				afterIndex = false
			} else {
				_, _, i = parseNum(format, i, end)
			}
		}
		if !afterIndex {
			i, _ = argNumber(i)
		}
		if i >= end {
			break // %!(NOVERB)
		}
		verb, size := rune(format[i]), 1
		if verb >= utf8.RuneSelf {
			verb, size = utf8.DecodeRuneInString(format[i:])
		}
		i += size
		switch {
		case verb == '%':
		case !goodArgNum: // %!v(BADINDEX)
		case argNum >= n: // %!v(MISSING)
		default:
			verbs[argNum] = append(verbs[argNum], verb)
			argNum++
		}
	}
	if !reordered {
		for k := argNum; k < n; k++ {
			verbs[k] = append(verbs[k], '!')
		}
	}
	return verbs
}

// parseArgNumber is fmt's parseArgNumber: the index of "[n]" at the start of
// format, the length of the bracket text, and whether it is a number.
func parseArgNumber(format string) (index, wid int, ok bool) {
	if len(format) < 3 {
		return 0, 1, false
	}
	for i := 1; i < len(format); i++ {
		if format[i] == ']' {
			width, ok, newi := parseNum(format, 1, i)
			if !ok || newi != i {
				return 0, i + 1, false
			}
			return width - 1, i + 1, true
		}
	}
	return 0, 1, false
}

// parseNum is fmt's parsenum: a number at s[start:end] and the index after
// it; a number above 1e6 ends the read at end.
func parseNum(s string, start, end int) (num int, isnum bool, newi int) {
	if start >= end {
		return 0, false, end
	}
	for newi = start; newi < end && '0' <= s[newi] && s[newi] <= '9'; newi++ {
		if num > 1e6 || num < -1e6 {
			return 0, false, end
		}
		num = num*10 + int(s[newi]-'0')
		isnum = true
	}
	return
}
