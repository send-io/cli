package tmpl

// RootName is a name a template reads from the top level of its data, where
// it is first read. Line and Col are 1-based (Col counts bytes, as in
// ParseError).
type RootName struct {
	Name      string
	Line, Col int
}

// RootNames lists the names t reads from the top level of its data, each
// once, in order of first use: the first part of every path read while the
// context is still the root (outside #each, #with and sections on a value,
// whose bodies read from another object), and @root.x anywhere. Helper
// names, @index and the like, and ../ paths are not names. The template
// checker uses it to find variables a template uses but does not declare.
func (t *Template) RootNames() []RootName {
	w := &nameWalk{seen: map[string]bool{}}
	w.nodes(t.root, true)
	return w.out
}

type nameWalk struct {
	out  []RootName
	seen map[string]bool
}

func (w *nameWalk) add(name string, line, col int) {
	if name != "" && !w.seen[name] {
		w.seen[name] = true
		w.out = append(w.out, RootName{name, line, col})
	}
}

func (w *nameWalk) path(p pathExpr, root bool, line, col int) {
	switch {
	case p.data:
		if len(p.parts) > 1 && p.parts[0] == "root" {
			w.add(p.parts[1], line, col)
		}
	case root && p.depth == 0 && len(p.parts) > 0:
		w.add(p.parts[0], line, col)
	}
}

func (w *nameWalk) expr(e expr, root bool, line, col int) {
	switch e.kind {
	case ePath:
		w.path(e.path, root, line, col)
	case eSub:
		w.call(e.sub, root, line, col)
	}
}

// call: with arguments the head is a helper name, not a value.
func (w *nameWalk) call(c *call, root bool, line, col int) {
	if len(c.params) == 0 && len(c.hash) == 0 {
		w.expr(c.head, root, line, col)
		return
	}
	for _, p := range c.params {
		w.expr(p, root, line, col)
	}
	for _, h := range c.hash {
		w.expr(h.val, root, line, col)
	}
}

func (w *nameWalk) nodes(ns []node, root bool) {
	for _, n := range ns {
		switch n := n.(type) {
		case *mustacheNode:
			if n.merge {
				w.path(n.path, root, n.line, n.col)
			} else {
				w.call(n.c, root, n.line, n.col)
			}
		case *blockNode:
			w.block(n, root)
		}
	}
}

// block mirrors renderer.block: which parts of a block render in the same
// context as the block itself.
func (w *nameWalk) block(b *blockNode, root bool) {
	c := b.c
	name := c.simpleName()
	inner := root
	switch {
	case b.inverted:
		w.expr(c.head, root, b.line, b.col)
	case name == "with" || name == "each":
		w.call(c, root, b.line, b.col)
		inner = false
	case blockHelpers[name] > 0 || len(c.params) > 0 || len(c.hash) > 0:
		w.call(c, root, b.line, b.col) // #if, #unless, a value helper as a block
	default:
		w.expr(c.head, root, b.line, b.col) // a section on a value
		inner = false
	}
	w.nodes(b.body, inner)
	w.nodes(b.inverse, root)
}
