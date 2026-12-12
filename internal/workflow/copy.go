package workflow

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"slices"
)

// CaptureRule answers the members that take the place of a node's `capturedOutput` in a copied read, written last
// in the node. kind is the node's `type`, "" when it has no string one.
type CaptureRule func(kind string, capture jsontext.Value) []Member

// CopyRead is raw re-encoded with each `state.root` node's `capturedOutput` replaced by rule's members. Only a
// reply that does not parse is an error.
func CopyRead(raw []byte, rule CaptureRule) ([]byte, error) {
	c := newReadCopy(raw, rule, false)
	if err := c.top(); err != nil {
		return nil, err
	}
	return c.served(), nil
}

// CopyIndexed is CopyRead's copy and, from the same pass, its index: IndexRead of the copy, each value a slice
// of it. A copy IndexRead refuses (its top level, `state` or `root` is not an object) answers the copy with the
// refusal; a reply that does not parse answers no copy.
func CopyIndexed(raw []byte, rule CaptureRule) ([]byte, ReadIndex, error) {
	c := newReadCopy(raw, rule, true)
	if err := c.top(); err != nil {
		return nil, ReadIndex{}, fmt.Errorf("index inspect: %w", err)
	}
	served := c.served()
	if c.refused != nil {
		return served, ReadIndex{}, fmt.Errorf("index inspect: %w", c.refused)
	}
	return served, c.index(served), nil
}

// readCopy is one pass of CopyRead or CopyIndexed. Indexing records each value's place in the output, since the
// encoder may hold bytes back until the copy ends; index resolves the places once it has.
type readCopy struct {
	refused error
	dec     *jsontext.Decoder
	enc     *jsontext.Encoder
	rule    CaptureRule
	root    *copiedNode
	head    []copiedMember
	// open is the members of the nodes being copied, innermost last; a node takes its own at its end.
	open    []copiedMember
	out     bytes.Buffer
	plan    span
	indexed bool
}

// span is a value's place in the output: from the end of what preceded it, so its delimiter included, to its end.
type span struct{ from, to int64 }

type copiedMember struct {
	name string
	at   span
}

// copiedNode is a node as copied: its members other than `children`, in the copy's order, and its node children.
type copiedNode struct {
	members  []copiedMember
	children []*copiedNode
}

func newReadCopy(raw []byte, rule CaptureRule, indexed bool) *readCopy {
	c := &readCopy{dec: jsontext.NewDecoder(bytes.NewReader(raw), indexLenient...), rule: rule, indexed: indexed}
	c.out.Grow(len(raw) / 2)
	c.enc = jsontext.NewEncoder(&c.out, indexLenient...)
	return c
}

func (c *readCopy) served() []byte { return bytes.TrimRight(c.out.Bytes(), "\n") }

// refuse records a shape the index refuses; the copy goes on.
func (c *readCopy) refuse() {
	if c.refused == nil {
		c.refused = fmt.Errorf("want an object, have %v", c.dec.PeekKind())
	}
}

func (c *readCopy) top() error {
	if c.dec.PeekKind() != '{' {
		c.refuse()
		return c.value()
	}
	return c.object(func(name string) error {
		switch name {
		case memberState:
			return c.state()
		case "nodePlan":
			at, err := c.valueAt()
			c.plan = at
			return err
		}
		return c.value()
	})
}

func (c *readCopy) state() error {
	if c.dec.PeekKind() != '{' {
		c.refuse()
		return c.value()
	}
	return c.object(func(name string) error {
		if name != memberRoot {
			at, err := c.valueAt()
			if c.indexed {
				c.head = append(c.head, copiedMember{name: name, at: at})
			}
			return err
		}
		if c.dec.PeekKind() != '{' {
			c.refuse()
			return c.value()
		}
		n, err := c.node()
		c.root = n
		return err
	})
}

// object copies the object at the decoder, handing each member's name to inner once the name is written; inner
// copies the value.
func (c *readCopy) object(inner func(name string) error) error {
	if err := c.token(); err != nil {
		return err
	}
	for c.dec.PeekKind() != '}' {
		tok, err := c.dec.ReadToken()
		if err != nil {
			return err
		}
		if err := c.enc.WriteToken(tok); err != nil {
			return err
		}
		if err := inner(tok.String()); err != nil {
			return err
		}
	}
	return c.token()
}

// node copies the node object at the decoder and its node children, holding its capture back to its end.
func (c *readCopy) node() (*copiedNode, error) {
	if err := c.token(); err != nil {
		return nil, err
	}
	n := &copiedNode{}
	start := len(c.open)
	var held heldCapture
	for c.dec.PeekKind() != '}' {
		if err := c.nodeMember(n, &held); err != nil {
			return nil, err
		}
	}
	if err := c.writeCapture(&held); err != nil {
		return nil, err
	}
	if c.indexed {
		n.members = slices.Clone(c.open[start:])
		c.open = c.open[:start]
	}
	return n, c.token()
}

// heldCapture is what node holds of a node until its end: its type and its capture.
type heldCapture struct {
	kind    string
	capture jsontext.Value
}

// nodeMember copies the node's next member, holding back its capture.
func (c *readCopy) nodeMember(n *copiedNode, held *heldCapture) error {
	tok, err := c.dec.ReadToken()
	if err != nil {
		return err
	}
	name := tok.String()
	if name == "capturedOutput" {
		v, rErr := c.dec.ReadValue()
		held.capture = v.Clone()
		return rErr
	}
	if wErr := c.enc.WriteToken(jsontext.String(name)); wErr != nil {
		return wErr
	}
	if name == "children" && c.dec.PeekKind() == '[' {
		return c.children(n)
	}
	v, err := c.dec.ReadValue()
	if err != nil {
		return err
	}
	if name == "type" && v.Kind() == '"' {
		if t, uErr := jsontext.AppendUnquote(nil, v); uErr == nil {
			held.kind = string(t)
		}
	}
	return c.member(name, v)
}

// writeCapture writes the rule's members for a held capture, last in its node.
func (c *readCopy) writeCapture(held *heldCapture) error {
	if held.capture == nil {
		return nil
	}
	for _, m := range c.rule(held.kind, held.capture) {
		if err := c.enc.WriteToken(jsontext.String(m.Name)); err != nil {
			return err
		}
		if err := c.member(m.Name, m.Value); err != nil {
			return err
		}
	}
	return nil
}

// children copies a node's `children` array; an element that is not an object is copied and indexed as no node.
func (c *readCopy) children(n *copiedNode) error {
	if err := c.token(); err != nil {
		return err
	}
	for c.dec.PeekKind() != ']' {
		if c.dec.PeekKind() != '{' {
			if err := c.value(); err != nil {
				return err
			}
			continue
		}
		k, err := c.node()
		if err != nil {
			return err
		}
		if c.indexed {
			n.children = append(n.children, k)
		}
	}
	return c.token()
}

// member writes an open node's member value, its name already written.
func (c *readCopy) member(name string, v jsontext.Value) error {
	from := c.enc.OutputOffset()
	if err := c.enc.WriteValue(v); err != nil {
		return err
	}
	if c.indexed {
		c.open = append(c.open, copiedMember{name: name, at: span{from, c.enc.OutputOffset()}})
	}
	return nil
}

func (c *readCopy) token() error {
	t, err := c.dec.ReadToken()
	if err != nil {
		return err
	}
	return c.enc.WriteToken(t)
}

func (c *readCopy) value() error {
	v, err := c.dec.ReadValue()
	if err != nil {
		return err
	}
	return c.enc.WriteValue(v)
}

func (c *readCopy) valueAt() (span, error) {
	from := c.enc.OutputOffset()
	err := c.value()
	return span{from, c.enc.OutputOffset()}, err
}

// index is the recorded places resolved against served, the whole output.
func (c *readCopy) index(served []byte) ReadIndex {
	at := func(s span) []byte {
		return slices.Clip(bytes.TrimLeft(served[s.from:s.to], ":,"))
	}
	ix := ReadIndex{Nodes: map[string]IndexedNode{}}
	for _, m := range c.head {
		ix.Head = append(ix.Head, Member{Name: m.name, Value: at(m.at)})
	}
	if c.plan.to > 0 {
		ix.Plan = at(c.plan)
	}
	if c.root != nil {
		c.root.index(&ix, at, nil, "", "", 0)
	}
	return ix
}

// index enters n and its node children as indexNode.index does, each read as readIndexNode reads it from the copy.
func (n *copiedNode) index(ix *ReadIndex, at func(span) []byte, trail []string, parentKey, parentType string, i int) {
	var read indexNode
	size := 2
	for _, m := range n.members {
		size += len(m.name) + 4 + int(m.at.to-m.at.from)
	}
	own := make([]byte, 0, size)
	own = append(own, '{')
	for j, m := range n.members {
		if j > 0 {
			own = append(own, ',')
		}
		v := at(m.at)
		own, _ = jsontext.AppendQuote(own, m.name)
		own = append(own, ':')
		own = append(own, v...)
		read.member(m.name, v)
	}
	own = append(own, '}')
	read.own = own
	path, key := ix.enter(&read, trail, parentKey, parentType, i)
	for j, k := range n.children {
		k.index(ix, at, path, key, read.kind, j)
	}
}
