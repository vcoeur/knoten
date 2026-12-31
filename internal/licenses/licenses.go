// Package licenses holds the licenses of everything in the program. `make go-notices` writes them, and this package embeds them.
package licenses

import "embed"

// Git has the empty file licenses.txt.keep, so that the program also compiles without the text. No other file of the folder gets in.
//
//go:embed notices/licenses.txt*
var embedded embed.FS

// Text returns the license of knoten and those of its libraries, or false if the program was built without them.
func Text() (string, bool) {
	content, err := embedded.ReadFile("notices/licenses.txt")
	return string(content), err == nil
}
