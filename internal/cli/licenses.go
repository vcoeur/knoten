package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/licenses"
)

// licensesText is replaced by tests, because most builds have no text.
var licensesText = licenses.Text

func (p *program) licensesCommand() *cobra.Command {
	return p.command("licenses", "Show the licenses of knoten and of everything in it", func(context.Context, caller, []string) (result, error) {
		text, isThere := licensesText()
		if !isThere {
			return result{}, failed(kindSystem, "this knoten was built without the licenses of its libraries. `make go-notices` and then `make go-build` add them")
		}
		return result{data: map[string]string{"licenses": text}, text: text}, nil
	})
}
