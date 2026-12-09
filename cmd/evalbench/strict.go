package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

var unknownFieldRe = regexp.MustCompile(`^line (\d+): field (.+) not found in type (.+)$`)

func strictYAML(name string, b []byte, v any) error {
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	err := d.Decode(v)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	var msgs []string
	var te *yaml.TypeError
	if errors.As(err, &te) {
		types := structKeys(reflect.TypeOf(v))
		for _, e := range te.Errors {
			m := unknownFieldRe.FindStringSubmatch(e)
			if m == nil {
				msgs = append(msgs, name+": "+e)
				continue
			}
			if m[2] == "gate" && m[3] == "main.Experiment" {
				continue
			}
			keys := types[m[3]]
			hint := ""
			if k := closestKey(m[2], keys); k != "" {
				hint = fmt.Sprintf(" (did you mean %q?)", k)
			} else if _, ok := v.(*Experiment); ok && m[3] == "main.Experiment" {
				if k := closestKey(m[2], yamlKeys(reflect.TypeOf(Variant{}))); k != "" {
					hint = fmt.Sprintf(" (did you mean %q under baseline: or a variant?)", k)
				}
			}
			msgs = append(msgs, fmt.Sprintf("%s:%s: unknown key %q%s", name, m[1], m[2], hint))
		}
	} else if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	var root yaml.Node
	if yaml.Unmarshal(b, &root) != nil || len(root.Content) == 0 {
		root.Content = []*yaml.Node{nil}
	}
	switch v.(type) {
	case *Experiment:
		msgs = append(msgs, checkVariantNode(name, mapValue(root.Content[0], "baseline"))...)
		if vs := mapValue(root.Content[0], "variants"); vs != nil && vs.Kind == yaml.MappingNode {
			for i := 1; i < len(vs.Content); i += 2 {
				msgs = append(msgs, checkVariantNode(name, vs.Content[i])...)
			}
		}
	case *SuiteDef:
		msgs = append(msgs, checkVariantNode(name, mapValue(root.Content[0], "defaults"))...)
	}
	if len(msgs) > 0 {
		return errors.New(strings.Join(msgs, "\n"))
	}
	return nil
}

func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func checkVariantNode(name string, n *yaml.Node) []string {
	var msgs []string
	check := func(n *yaml.Node, keys []string) {
		if n == nil || n.Kind != yaml.MappingNode {
			return
		}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if slices.Contains(keys, k.Value) {
				continue
			}
			hint := ""
			if c := closestKey(k.Value, keys); c != "" {
				hint = fmt.Sprintf(" (did you mean %q?)", c)
			}
			msgs = append(msgs, fmt.Sprintf("%s:%d: unknown key %q%s", name, k.Line, k.Value, hint))
		}
	}
	check(n, yamlKeys(reflect.TypeOf(Variant{})))
	if m := mapValue(n, "mcp"); m != nil && m.Kind == yaml.MappingNode {
		for i := 1; i < len(m.Content); i += 2 {
			check(m.Content[i], yamlKeys(reflect.TypeOf(MCPServer{})))
		}
	}
	return msgs
}

func yamlKeys(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("yaml")
		name, opts, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		if strings.Contains(","+opts+",", ",inline,") {
			out = append(out, yamlKeys(f.Type)...)
			continue
		}
		if name == "" {
			name = strings.ToLower(f.Name)
		}
		out = append(out, name)
	}
	return out
}

func structKeys(t reflect.Type) map[string][]string {
	out := map[string][]string{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return
		}
		if _, ok := out[t.String()]; ok {
			return
		}
		out[t.String()] = yamlKeys(t)
		for i := 0; i < t.NumField(); i++ {
			if t.Field(i).IsExported() {
				walk(t.Field(i).Type)
			}
		}
	}
	walk(t)
	return out
}

func closestKey(bad string, keys []string) string {
	best, bestD := "", 1<<30
	for _, k := range keys {
		d := editDistance(bad, k)
		ok := d <= max(1, len(k)/3)
		for _, tok := range strings.FieldsFunc(bad, func(r rune) bool { return r == '_' || r == '-' }) {
			if tok == k {
				ok = true
			}
		}
		if len(bad) >= 3 && len(k) >= 3 && (strings.HasPrefix(k, bad) || strings.HasPrefix(bad, k)) {
			ok = true
		}
		if ok && d < bestD {
			best, bestD = k, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev = cur
	}
	return prev[len(b)]
}
