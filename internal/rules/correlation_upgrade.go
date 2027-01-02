package rules

import (
	"fmt"
	"slices"
	"strings"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// A correlation rule's when saved before #4604 (ADR-4604) named the event that
// follows event and its cause related_event, and read a component's facts off
// the event itself. UpgradeCorrelationWhen writes the same question in today's
// names. It reads the expression as a tree and changes only the names it finds
// there, in the author's own text, so a text, a comment or a map's key that
// spells one stays as it is. A use it cannot follow is an error.
func UpgradeCorrelationWhen(src string) (string, error) {
	tree, parsed, err := expression.ParseTree(src, correlationParse)
	if err != nil {
		return "", err
	}
	u := upgrader{src: []rune(src), parsed: []rune(parsed)}
	u.walk(tree, nil)
	if u.err != nil {
		return "", u.err
	}
	slices.SortFunc(u.edits, func(a, b edit) int { return b.from - a.from })
	out := u.src
	for _, e := range u.edits {
		out = slices.Concat(out[:e.from], []rune(e.text), out[e.to:])
	}
	return string(out), nil
}

type edit struct {
	from, to int
	text     string
}

type upgrader struct {
	src, parsed []rune
	edits       []edit
	err         error
}

// swapped is what each side was before #4604 is now.
var swapped = map[string]string{SideEvent: SideRelatedEvent, SideRelatedEvent: SideEvent}

func (u *upgrader) fail(format string, args ...any) {
	if u.err == nil {
		u.err = fmt.Errorf(format, args...)
	}
}

// replace puts text where the name was is written, quoted or not.
func (u *upgrader) replace(at ast.Node, was, text string) {
	from, to := at.Location().From, at.Location().To
	if from < 0 || to > len(u.src) || from >= to {
		u.fail("%s is not where the expression was read", was)
		return
	}
	written := string(u.src[from:to])
	i := strings.Index(written, was)
	if i < 0 {
		u.fail("%s is not written by its name", was)
		return
	}
	from += len([]rune(written[:i]))
	u.edits = append(u.edits, edit{from, from + len([]rune(was)), text})
}

// walk visits n, whose parent is up, nil at the top.
func (u *upgrader) walk(n ast.Node, up ast.Node) {
	switch x := n.(type) {
	case *ast.IdentifierNode:
		u.name(x, up)
	case *ast.VariableDeclaratorNode:
		if swapped[x.Name] != "" || x.Name == "relationship" {
			u.fail("let %s hides a name the rule reads", x.Name)
		}
	}
	for _, c := range childSlots(n) {
		u.walk(*c, n)
	}
}

// name rewrites one use of a side or of the relationship.
func (u *upgrader) name(id *ast.IdentifierNode, up ast.Node) {
	other := swapped[id.Value]
	if id.Value == "$env" {
		u.fail("$env reads every name at once")
		return
	}
	if other == "" && id.Value != "relationship" {
		return
	}
	member, ok := up.(*ast.MemberNode)
	var field *ast.StringNode
	if ok && member.Node == ast.Node(id) {
		field, ok = member.Property.(*ast.StringNode)
	} else {
		ok = false
	}
	if !ok {
		u.fail("%s is read other than by the name of one of its fields", id.Value)
		return
	}
	if id.Value == "relationship" {
		switch field.Value {
		case "protocol":
		case "event_port":
			u.replace(field, field.Value, "related_event_port")
		case "related_event_port":
			u.replace(field, field.Value, "event_port")
		default:
			u.fail("relationship has no %s", field.Value)
		}
		return
	}
	switch field.Value {
	case "type", "product", "value", "has":
		u.replace(id, id.Value, other+"."+fieldComponent)
	case fieldComponent:
		u.replace(id, id.Value, other)
	default:
		u.fail("%s has no %s", id.Value, field.Value)
	}
}
