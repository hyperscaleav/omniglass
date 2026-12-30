package expression

import (
	"errors"
	"reflect"
	"slices"
	"sync"

	"github.com/expr-lang/expr/ast"
)

// Partial runs an expression when some of what it reads is unknown. It splits the
// expression where it chooses: and, or, not, and a condition. Each part between
// those is run on its own, and one that reads anything unknown is unknown. So
// `a || b` is true when a is, whatever b would say, and a test never comes out
// true, or false, because a value is not there. Safe for concurrent use.
type Partial struct {
	source string
	env    Env
	root   *part
	nodes  int
}

// part is one node of a split expression: a choice between kids, or a leaf that is
// run whole.
type part struct {
	op   string // "and", "or", "not", "if", or "" for a leaf
	kids []*part

	at     int      // the leaf's place in the walk of the tree
	lets   []int    // the places of the lets around it, the outermost first
	reads  []string // what it reads, as the caller names it
	result Result

	once sync.Once
	prog *Program
	err  error
}

// NewPartial splits source, which compiles against env. reads is given the parsed
// tree (ParseTyped's) and returns what names the things a node of it reads, itself and all below;
// a name is whatever Run's unknown is asked about.
func NewPartial(source string, env Env, reads func(root ast.Node) func(ast.Node) []string) (*Partial, error) {
	root, err := ParseTyped(source, env)
	if err != nil {
		return nil, err
	}
	places := &placer{at: map[ast.Node]int{}}
	ast.Walk(&root, places)
	s := splitter{places: places.at, reads: reads(root)}
	return &Partial{source: source, env: env, root: s.split(root, nil, env.result), nodes: places.n}, nil
}

// ParseTyped is ParseTree with the type Expr's checker gives each node on it, for a
// site that asks what an expression is rather than how it is written. It compiles
// the source, so it is for a caller that keeps what it works out.
func ParseTyped(source string, env Env) (ast.Node, error) {
	root, src, err := ParseTree(source, env)
	if err != nil {
		return nil, err
	}
	var types []reflect.Type
	// Expr checks the tree before the first visitor walks it, in the order this
	// walks the same tree below.
	if _, err := compile(src, source, env, nil, visitFunc(func(n *ast.Node) { types = append(types, (*n).Type()) })); err != nil {
		return nil, err
	}
	at := 0
	ast.Walk(&root, visitFunc(func(n *ast.Node) {
		(*n).SetType(types[at])
		at++
	}))
	return root, nil
}

// placer numbers the nodes of a tree in the order Expr's walk visits them, which
// is the same each time the same source is parsed.
type placer struct {
	at map[ast.Node]int
	n  int
}

func (p *placer) Visit(node *ast.Node) {
	p.at[*node] = p.n
	p.n++
}

type splitter struct {
	places map[ast.Node]int
	reads  func(ast.Node) []string
}

// split is the part a node is. lets are the lets it is inside of.
func (s splitter) split(n ast.Node, lets []*ast.VariableDeclaratorNode, result Result) *part {
	kids := func(op string, of ...*part) *part { return &part{op: op, kids: of} }
	switch x := n.(type) {
	case *ast.VariableDeclaratorNode:
		return s.split(x.Expr, append(slices.Clone(lets), x), result)
	case *ast.BinaryNode:
		switch x.Operator {
		case "and", "&&":
			return kids("and", s.split(x.Left, lets, Bool), s.split(x.Right, lets, Bool))
		case "or", "||":
			return kids("or", s.split(x.Left, lets, Bool), s.split(x.Right, lets, Bool))
		}
	case *ast.UnaryNode:
		if x.Operator == "not" || x.Operator == "!" {
			return kids("not", s.split(x.Node, lets, Bool))
		}
	case *ast.ConditionalNode:
		return kids("if", s.split(x.Cond, lets, Bool), s.split(x.Exp1, lets, result), s.split(x.Exp2, lets, result))
	}
	leaf := &part{at: s.places[n], result: result, reads: s.reads(n)}
	named := names(n)
	// A let counts when the leaf names it, or a let that counts does.
	for _, l := range slices.Backward(lets) {
		if !named[l.Name] {
			continue
		}
		leaf.lets = append(leaf.lets, s.places[l])
		leaf.reads = append(leaf.reads, s.reads(l.Value)...)
		for name := range names(l.Value) {
			named[name] = true
		}
	}
	slices.Reverse(leaf.lets)
	return leaf
}

// names is every name an expression uses.
func names(n ast.Node) map[string]bool {
	v := nameVisitor{}
	ast.Walk(&n, v)
	return v
}

type nameVisitor map[string]bool

func (v nameVisitor) Visit(node *ast.Node) {
	if id, ok := (*node).(*ast.IdentifierNode); ok {
		v[id.Value] = true
	}
}

// Run evaluates the expression on input, a value of the site's env struct type,
// with the reads unknown is true of left out. known is false when the result needs
// one of them. onFail says what a part that fails to run means; nil is Fails. It is
// asked only when one does.
func (p *Partial) Run(input any, unknown func(read string) bool, onFail func() OnFail) (out any, known bool, err error) {
	if onFail == nil {
		onFail = func() OnFail { return Fails }
	}
	return p.run(p.root, input, unknown, onFail)
}

// OnFail is what it means that a part of an expression fails to run, as one does that
// reads the second of a list of one.
type OnFail int

const (
	// Fails is a fault of the expression: the whole of it fails, but for what an
	// unknown side of an and or an or may have kept from being run.
	Fails OnFail = iota
	// Unknown is that a list went on without some of its items: the part is unknown.
	Unknown
	// Waits is that an item is not there yet: the whole fails, unknown side or not.
	Waits
)

func (p *Partial) run(n *part, input any, unknown func(string) bool, onFail func() OnFail) (any, bool, error) {
	if n.op == "" {
		if slices.ContainsFunc(n.reads, unknown) {
			return nil, false, nil
		}
		prog, err := p.program(n)
		if err != nil {
			return nil, false, err
		}
		out, err := prog.Run(input)
		if e := (*Error)(nil); errors.As(err, &e) && e.Phase == PhaseRun && onFail() == Unknown {
			return nil, false, nil
		}
		return out, err == nil, err
	}
	first, known, err := p.run(n.kids[0], input, unknown, onFail)
	if err != nil {
		return nil, false, err
	}
	yes, _ := first.(bool)
	switch n.op {
	case "not":
		return !yes, known, nil
	case "if":
		switch {
		case !known:
			return nil, false, nil
		case yes:
			return p.run(n.kids[1], input, unknown, onFail)
		}
		return p.run(n.kids[2], input, unknown, onFail)
	}
	decides := n.op == "or" // the side that settles it alone
	if known && yes == decides {
		return decides, true, nil
	}
	second, too, err := p.run(n.kids[1], input, unknown, onFail)
	if known {
		return second, too, err
	}
	// The first side may be what makes the second safe to run, so what fails here
	// says no more than that the answer is unknown, unless it waits for an item.
	if err != nil && onFail() == Waits {
		return nil, false, err
	}
	if yes, _ = second.(bool); err == nil && too && yes == decides {
		return decides, true, nil
	}
	return nil, false, nil
}

// program is a leaf's program, compiled the first time it is run.
func (p *Partial) program(n *part) (*Program, error) {
	n.once.Do(func() {
		env := p.env
		env.result = n.result
		src, _ := oneListForms(p.source, env)
		n.prog, n.err = compile(src, p.source, env, nil, &picker{part: n, nodes: p.nodes})
	})
	return n.prog, n.err
}

// picker is an expr.Patch visitor that puts one leaf, inside the lets it names, in
// place of the whole tree. The walk visits the root last, so by then it has seen
// the rest. It goes before every other visitor, while the tree is as it was parsed.
type picker struct {
	part  *part
	nodes int // how many the whole tree has
	n     int
	leaf  ast.Node
	lets  []*ast.VariableDeclaratorNode // the innermost first
}

func (k *picker) Visit(node *ast.Node) {
	if k.n == k.part.at {
		k.leaf = *node
	}
	if l, ok := (*node).(*ast.VariableDeclaratorNode); ok && slices.Contains(k.part.lets, k.n) {
		k.lets = append(k.lets, l)
	}
	k.n++
	if k.n != k.nodes {
		return
	}
	for _, l := range k.lets {
		let := &ast.VariableDeclaratorNode{Name: l.Name, Value: l.Value, Expr: k.leaf}
		let.SetLocation(l.Location())
		k.leaf = let
	}
	*node = k.leaf
}
