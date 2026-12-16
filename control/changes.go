package control

import (
	"errors"
	"strings"
)

// Changes is the set of state areas that changed between two state events.
type Changes uint8

// Change areas, in wire order.
const (
	ChangeFocus Changes = 1 << iota
	ChangeWindow
	ChangeWorkspace
	ChangeGeometry
	ChangeOther
)

var changeNames = [...]string{"focus", "window", "workspace", "geometry", "other"}

// Has reports whether every bit of x is set and x is not empty.
func (c Changes) Has(x Changes) bool { return x != 0 && c&x == x }

// String joins the set names with commas in fixed order; "" for none.
func (c Changes) String() string {
	var b strings.Builder
	for i, n := range changeNames {
		if c&(1<<i) != 0 {
			if b.Len() > 0 {
				b.WriteByte(',')
			}
			b.WriteString(n)
		}
	}
	return b.String()
}

// MarshalJSON encodes the set as an array of names in fixed order.
func (c Changes) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, 64)
	b = append(b, '[')
	first := true
	for i, n := range changeNames {
		if c&(1<<i) == 0 {
			continue
		}
		if !first {
			b = append(b, ',')
		}
		first = false
		b = append(b, '"')
		b = append(b, n...)
		b = append(b, '"')
	}
	return append(b, ']'), nil
}

var errChanges = errors.New("neferwl: invalid changed list")

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// UnmarshalJSON decodes null or an array of strings without allocating.
// Unknown names set ChangeOther.
func (c *Changes) UnmarshalJSON(b []byte) error {
	i, n := 0, len(b)
	skip := func() {
		for i < n && isSpace(b[i]) {
			i++
		}
	}
	skip()
	if i < n && b[i] == 'n' {
		if string(b[i:]) != "null" && string(trimRight(b[i:])) != "null" {
			return errChanges
		}
		*c = 0
		return nil
	}
	if i >= n || b[i] != '[' {
		return errChanges
	}
	i++
	var out Changes
	skip()
	if i < n && b[i] == ']' {
		i++
	} else {
		for {
			skip()
			if i >= n || b[i] != '"' {
				return errChanges
			}
			i++
			start := i
			for i < n && b[i] != '"' {
				if b[i] == '\\' {
					return errChanges
				}
				i++
			}
			if i >= n {
				return errChanges
			}
			out |= changeBit(b[start:i])
			i++
			skip()
			if i >= n {
				return errChanges
			}
			if b[i] == ',' {
				i++
				continue
			}
			if b[i] == ']' {
				i++
				break
			}
			return errChanges
		}
	}
	skip()
	if i != n {
		return errChanges
	}
	*c = out
	return nil
}

func trimRight(b []byte) []byte {
	for len(b) > 0 && isSpace(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return b
}

func changeBit(name []byte) Changes {
	for i, n := range changeNames {
		if string(name) == n {
			return 1 << i
		}
	}
	return ChangeOther
}
