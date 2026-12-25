package steam

import (
	"errors"
	"strings"
)

// Node is a block of one of Steam's text files (.vdf, .acf): keys with either
// a text or a block of their own. Keys ignore case, as Steam does.
type Node struct {
	keys   []string
	text   map[string]string
	blocks map[string]*Node
}

func newNode() *Node { return &Node{text: map[string]string{}, blocks: map[string]*Node{}} }

// Text returns the text at a path of keys, or "".
func (n *Node) Text(path ...string) string {
	if len(path) == 0 {
		return ""
	}
	if b := n.Block(path[:len(path)-1]...); b != nil {
		return b.text[strings.ToLower(path[len(path)-1])]
	}
	return ""
}

// Block returns the block at a path of keys, or nil.
func (n *Node) Block(path ...string) *Node {
	for _, k := range path {
		if n == nil {
			return nil
		}
		n = n.blocks[strings.ToLower(k)]
	}
	return n
}

// Keys are the keys of the block in the order of the file.
func (n *Node) Keys() []string {
	if n == nil {
		return nil
	}
	return n.keys
}

// ParseVDF reads one of Steam's text files.
func ParseVDF(data []byte) (*Node, error) {
	p := &vdfParser{s: strings.TrimPrefix(string(data), "\ufeff")}
	root := newNode()
	if err := p.block(root, false, 0); err != nil {
		return nil, err
	}
	return root, nil
}

type vdfParser struct {
	s string
	i int
}

var errVDF = errors.New("not one of Steam's text files")

// next returns the next token: a text, "{" or "}". quoted tells a text that
// looks like a brace from a brace.
func (p *vdfParser) next() (tok string, quoted, ok bool) {
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			p.i++
			continue
		case strings.HasPrefix(p.s[p.i:], "//"):
			if j := strings.IndexByte(p.s[p.i:], '\n'); j >= 0 {
				p.i += j
			} else {
				p.i = len(p.s)
			}
			continue
		case c == '{' || c == '}':
			p.i++
			return string(c), false, true
		case c == '"':
			p.i++
			var b strings.Builder
			for p.i < len(p.s) && p.s[p.i] != '"' {
				if p.s[p.i] == '\\' && p.i+1 < len(p.s) {
					p.i++
					switch p.s[p.i] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte(p.s[p.i])
					}
				} else {
					b.WriteByte(p.s[p.i])
				}
				p.i++
			}
			p.i++
			return b.String(), true, true
		}
		start := p.i
		for p.i < len(p.s) && !strings.ContainsRune(" \t\r\n{}\"", rune(p.s[p.i])) {
			p.i++
		}
		return p.s[start:p.i], true, true
	}
	return "", false, false
}

func (p *vdfParser) block(n *Node, inner bool, depth int) error {
	if depth > 64 {
		return errVDF
	}
	for {
		key, quoted, ok := p.next()
		if !ok {
			if inner {
				return errVDF
			}
			return nil
		}
		if !quoted {
			if key == "}" && inner {
				return nil
			}
			return errVDF
		}
		val, quoted, ok := p.next()
		if !ok {
			return errVDF
		}
		k := strings.ToLower(key)
		if _, t := n.text[k]; !t && n.blocks[k] == nil {
			n.keys = append(n.keys, key)
		}
		switch {
		case quoted:
			n.text[k] = val
		case val == "{":
			b := newNode()
			if err := p.block(b, true, depth+1); err != nil {
				return err
			}
			n.blocks[k] = b
		default:
			return errVDF
		}
	}
}
