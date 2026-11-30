package config

import (
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// Update the original YAML tree so comments and extension fields survive UI edits.
func updatedYAML(data []byte, before, after Config) ([]byte, error) {
	var doc, old, next yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if err := old.Encode(before); err != nil {
		return nil, err
	}
	if err := next.Encode(after); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return yaml.Marshal(after)
	}
	root := doc.Content[0]
	mergeYAML(root, &old, &next)
	return yaml.Marshal(&doc)
}

func field(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func mergeYAML(dst, old, next *yaml.Node) {
	if reflect.DeepEqual(old, next) {
		return
	}
	if dst.Kind == yaml.MappingNode && next.Kind == yaml.MappingNode {
		for i := 0; i < len(next.Content); i += 2 {
			key, value := next.Content[i], next.Content[i+1]
			prior := field(old, key.Value)
			if reflect.DeepEqual(prior, value) {
				continue
			}
			current := field(dst, key.Value)
			if current == nil {
				dst.Content = append(dst.Content, key, value)
				continue
			}
			if (key.Value == "watchDirs" || key.Value == "profiles") && current.Kind == yaml.SequenceNode && prior != nil {
				identity := "path"
				if key.Value == "profiles" {
					identity = "id"
				}
				mergeRows(current, prior, value, identity)
			} else {
				mergeYAML(current, prior, value)
			}
		}
		return
	}
	head, line, foot := dst.HeadComment, dst.LineComment, dst.FootComment
	*dst = *next
	dst.HeadComment, dst.LineComment, dst.FootComment = head, line, foot
}

func mergeRows(dst, old, next *yaml.Node, identity string) {
	keyFor := func(value string) string {
		if identity == "path" {
			return strings.ToLower(value)
		}
		return value
	}
	rows := func(seq *yaml.Node) map[string]*yaml.Node {
		found := map[string]*yaml.Node{}
		for _, row := range seq.Content {
			if p := field(row, identity); p != nil {
				found[keyFor(p.Value)] = row
			}
		}
		return found
	}
	originals, known := rows(dst), rows(old)
	var result []*yaml.Node
	for _, row := range next.Content {
		p := field(row, identity)
		if p != nil {
			key := keyFor(p.Value)
			if original := originals[key]; original != nil {
				mergeYAML(original, known[key], row)
				row = original
			}
		}
		result = append(result, row)
	}
	dst.Content = result
}
