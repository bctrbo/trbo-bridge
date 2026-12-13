package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// Get returns the value at a dotted key (e.g. "talkgroup.tg" or "audio") from
// the effective config, defaults included. Leaves come back as Go scalars or
// slices; inner keys as maps.
func Get(c Config, key string) (any, error) {
	var tree map[string]any
	b, err := yaml.Marshal(c)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(b, &tree); err != nil {
		return nil, err
	}
	var cur any = tree
	for _, part := range splitKey(key) {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unknown key %q", key)
		}
		if cur, ok = m[part]; !ok {
			return nil, fmt.Errorf("unknown key %q", key)
		}
	}
	return cur, nil
}

// KV is one key=value change. Value is YAML: "3027001" is a number,
// "[-20, 10, 100]" a list. Use Quote for free text.
type KV struct{ Key, Value string }

// Quote makes free text safe as a YAML value ("BC: north" would otherwise be a map).
func Quote(s string) string {
	b, _ := json.Marshal(s) // a JSON string is a valid YAML double-quoted scalar
	return string(b)
}

// Set changes one key in the bridge.yaml document and returns the new
// document. Comments and key order are kept. The result must parse and
// validate, or Set returns an error and the document is unchanged.
func Set(doc []byte, key, value string) ([]byte, Config, error) {
	return SetMany(doc, []KV{{key, value}})
}

// SetMany applies several changes, then parses and validates once, so
// changes that only make sense together (radio_id and source_id) can be made.
func SetMany(doc []byte, kvs []KV) ([]byte, Config, error) {
	var root yaml.Node
	if len(bytes.TrimSpace(doc)) == 0 {
		root = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	} else if err := yaml.Unmarshal(doc, &root); err != nil {
		return nil, Config{}, fmt.Errorf("bridge.yaml: %w", err)
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, Config{}, fmt.Errorf("bridge.yaml: top level must be a mapping")
	}
	for _, kv := range kvs {
		if err := setNode(root.Content[0], kv.Key, kv.Value); err != nil {
			return nil, Config{}, err
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return nil, Config{}, err
	}
	enc.Close()

	c, err := Parse(buf.Bytes())
	if err != nil {
		keys := make([]string, len(kvs))
		for i, kv := range kvs {
			keys[i] = kv.Key
		}
		return nil, Config{}, fmt.Errorf("unknown key or wrong type in %s: %w", strings.Join(keys, ", "), err)
	}
	if err := c.Validate(); err != nil {
		return nil, Config{}, err
	}
	return buf.Bytes(), c, nil
}

func setNode(m *yaml.Node, key, value string) error {
	parts := splitKey(key)
	if len(parts) == 0 {
		return fmt.Errorf("empty key")
	}
	if parts[0] == "schema" {
		return fmt.Errorf("schema is not settable")
	}
	var val yaml.Node
	if err := yaml.Unmarshal([]byte(value), &val); err != nil || len(val.Content) != 1 {
		return fmt.Errorf("value %q for %s is not valid YAML", value, key)
	}
	newVal := val.Content[0]

	for i, part := range parts {
		last := i == len(parts)-1
		idx := -1
		for j := 0; j+1 < len(m.Content); j += 2 {
			if m.Content[j].Value == part {
				idx = j + 1
				break
			}
		}
		if last {
			if idx >= 0 {
				old := m.Content[idx]
				newVal.HeadComment, newVal.LineComment, newVal.FootComment = old.HeadComment, old.LineComment, old.FootComment
				if old.Kind == yaml.SequenceNode {
					newVal.Style = old.Style
				}
				m.Content[idx] = newVal
			} else {
				m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: part}, newVal)
			}
			return nil
		}
		if idx < 0 {
			child := &yaml.Node{Kind: yaml.MappingNode}
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: part}, child)
			m = child
			continue
		}
		if m.Content[idx].Kind != yaml.MappingNode {
			return fmt.Errorf("%s is not a section", strings.Join(parts[:i+1], "."))
		}
		m = m.Content[idx]
	}
	return nil
}

func splitKey(key string) []string {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	return strings.Split(key, ".")
}
