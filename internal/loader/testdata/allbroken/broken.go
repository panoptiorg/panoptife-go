// Package allbroken fails type-check: extraction over it must be a loud
// error, never an empty CGF.
package allbroken

func F() int { return undefinedSymbol }
