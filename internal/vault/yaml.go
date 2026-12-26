package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"
)

// maxFrontMatter is far above what a note can keep, and keeps hostile YAML from taking long.
const maxFrontMatter = 8 << 20

// maxYAMLDepth is what JSON readers accept. It also stops a value that contains itself.
const maxYAMLDepth = 10_000

// maxYAMLNodes stops a few lines of YAML that repeat each other from growing into gigabytes.
const maxYAMLNodes = 1_000_000

// field is one key at the top of a front matter.
type field struct {
	key string
	// text is the value as written, if it is a single one.
	text string
	// json is the value as JSON.
	json string
}

// isEmpty tells whether a key has no value, so that nothing is lost without it.
func (f field) isEmpty() bool { return f.json == "null" || f.json == `""` }

// frontMatter is the YAML at the start of a file.
type frontMatter struct {
	fields []field
	// lost names what the YAML has and JSON cannot hold, such as comments.
	lost []string
}

func (f frontMatter) find(key string) (field, bool) {
	position := slices.IndexFunc(f.fields, func(found field) bool { return found.key == key })
	if position < 0 {
		return field{}, false
	}
	return f.fields[position], true
}

// readYAML reads a YAML mapping. A plain value is a number, true, false or null only if it is written as in JSON. Anything
// else, such as 007, yes or 2026-01-31, stays the text that it is, so no digit is lost.
func readYAML(text string) (frontMatter, error) {
	if len(text) > maxFrontMatter {
		return frontMatter{}, errors.New("it is too long")
	}
	// Older YAML takes these for line ends and would replace them by spaces.
	if strings.ContainsAny(text, "\u0085\u2028\u2029") {
		return frontMatter{}, errors.New("it has an unusual line separator")
	}
	var document yaml.Node
	if err := yaml.Load([]byte(text), &document, yaml.WithV3Defaults()); err != nil {
		return frontMatter{}, err
	}
	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return frontMatter{}, errors.New("it is not a list of keys and values")
	}
	reader := yamlReader{lost: map[string]bool{}}
	reader.noteLosses(&document)
	mapping := document.Content[0]
	reader.noteLosses(mapping)
	var found frontMatter
	seen := map[string]bool{}
	for position := 0; position < len(mapping.Content); position += 2 {
		key, value := mapping.Content[position], mapping.Content[position+1]
		name, err := reader.key(key)
		if err != nil {
			return frontMatter{}, err
		}
		if seen[name] {
			return frontMatter{}, fmt.Errorf("the key %q is given twice", name)
		}
		seen[name] = true
		var converted bytes.Buffer
		if err := reader.writeJSON(&converted, value); err != nil {
			return frontMatter{}, err
		}
		added := field{key: name, json: converted.String()}
		if value.Kind == yaml.ScalarNode {
			added.text = value.Value
		}
		found.fields = append(found.fields, added)
	}
	found.lost = slices.Sorted(maps.Keys(reader.lost))
	return found, nil
}

type yamlReader struct {
	nodes, depth int
	lost         map[string]bool
}

func (r *yamlReader) noteLosses(node *yaml.Node) {
	if node.HeadComment != "" || node.LineComment != "" || node.FootComment != "" {
		r.lost["a comment"] = true
	}
	if node.Style&yaml.TaggedStyle != 0 && node.ShortTag() != "!!str" {
		r.lost["the type "+node.Tag] = true
	}
}

func (r *yamlReader) key(node *yaml.Node) (string, error) {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node.Kind != yaml.ScalarNode {
		return "", errors.New("a key is not a text")
	}
	r.noteLosses(node)
	return node.Value, nil
}

func (r *yamlReader) writeJSON(target *bytes.Buffer, node *yaml.Node) error {
	if r.nodes++; r.nodes > maxYAMLNodes {
		return errors.New("it has too many values")
	}
	if target.Len() > maxFrontMatter {
		return errors.New("it is too long")
	}
	if r.depth++; r.depth > maxYAMLDepth {
		return errors.New("it is nested too deeply")
	}
	defer func() { r.depth-- }()
	r.noteLosses(node)
	switch node.Kind {
	case yaml.AliasNode:
		return r.writeJSON(target, node.Alias)
	case yaml.ScalarNode:
		isPlain := node.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0
		if isPlain && (node.Style&yaml.TaggedStyle == 0 || node.ShortTag() != "!!str") {
			target.WriteString(plainToJSON(node.Value))
		} else {
			target.WriteString(jsonText(node.Value))
		}
	case yaml.SequenceNode:
		target.WriteByte('[')
		for position, item := range node.Content {
			if position > 0 {
				target.WriteByte(',')
			}
			if err := r.writeJSON(target, item); err != nil {
				return err
			}
		}
		target.WriteByte(']')
	case yaml.MappingNode:
		target.WriteByte('{')
		for position := 0; position < len(node.Content); position += 2 {
			if position > 0 {
				target.WriteByte(',')
			}
			key, err := r.key(node.Content[position])
			if err != nil {
				return err
			}
			target.WriteString(jsonText(key) + ":")
			if err := r.writeJSON(target, node.Content[position+1]); err != nil {
				return err
			}
		}
		target.WriteByte('}')
	default:
		return errors.New("it has a value of an unknown sort")
	}
	return nil
}

var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][-+]?[0-9]+)?$`)

func plainToJSON(text string) string {
	switch {
	case text == "" || text == "~":
		return "null"
	case text == "null" || text == "true" || text == "false" || jsonNumber.MatchString(text):
		return text
	}
	return jsonText(text)
}

func jsonText(text string) string {
	encoded, err := json.Marshal(text)
	if err != nil {
		panic(err) // A string always has a JSON form.
	}
	return string(encoded)
}

// plainText matches texts that every YAML reader takes for a text without quotes.
var plainText = regexp.MustCompile(`^\pL[\pL\pN_./+()-]*( [\pL\pN_./+()-]+)*$`)

// otherMeanings are words that some YAML readers take for something else than a text.
var otherMeanings = regexp.MustCompile(`(?i)^(null|true|false|yes|no|on|off|y|n|nan|inf)$`)

func yamlText(text string) string {
	if len(text) < 500 && plainText.MatchString(text) && !otherMeanings.MatchString(text) {
		return text
	}
	var quoted strings.Builder
	quoted.WriteByte('"')
	for _, character := range text {
		switch {
		case character == '"' || character == '\\':
			quoted.WriteByte('\\')
			quoted.WriteRune(character)
		case character == '\n':
			quoted.WriteString(`\n`)
		case character == '\t':
			quoted.WriteString(`\t`)
		case character < 0x20 || character >= 0x7f && character < 0xa0:
			fmt.Fprintf(&quoted, `\x%02x`, character)
		case character < 0x10000 && !unicode.IsGraphic(character):
			fmt.Fprintf(&quoted, `\u%04x`, character)
		case !unicode.IsGraphic(character):
			fmt.Fprintf(&quoted, `\U%08x`, character)
		default:
			quoted.WriteRune(character)
		}
	}
	quoted.WriteByte('"')
	return quoted.String()
}

// longestSimpleKey is below the 1,024 characters after which YAML wants a question mark before a key.
const longestSimpleKey = 1000

func writeYAMLField(target *strings.Builder, key string, value any) {
	written := yamlText(key)
	if len(written) > longestSimpleKey {
		target.WriteString("? " + written + "\n")
		written = ""
	}
	target.WriteString(written + ": ")
	writeYAMLValue(target, value)
	target.WriteByte('\n')
}

// writeYAMLValue writes what a JSON decoder with UseNumber returns, on one line.
func writeYAMLValue(target *strings.Builder, value any) {
	switch value := value.(type) {
	case nil:
		target.WriteString("null")
	case bool:
		fmt.Fprint(target, value)
	case json.Number:
		target.WriteString(value.String())
	case string:
		target.WriteString(yamlText(value))
	case []any:
		target.WriteByte('[')
		for position, item := range value {
			if position > 0 {
				target.WriteString(", ")
			}
			writeYAMLValue(target, item)
		}
		target.WriteByte(']')
	case map[string]any:
		target.WriteByte('{')
		for position, key := range slices.Sorted(maps.Keys(value)) {
			if position > 0 {
				target.WriteString(", ")
			}
			written := yamlText(key)
			if len(written) > longestSimpleKey {
				written = "? " + written + " "
			}
			target.WriteString(written + ": ")
			writeYAMLValue(target, value[key])
		}
		target.WriteByte('}')
	default:
		panic(fmt.Sprintf("a JSON value of type %T", value))
	}
}
