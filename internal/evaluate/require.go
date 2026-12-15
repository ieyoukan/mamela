package evaluate

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/BurntSushi/toml"

	"github.com/ieyoukan/mamela/internal/graph"
)

// The stack can require a minimum set of resources, fields on every resource
// of a provider kind, and node kinds on each of them. These are assertions on
// evaluated output. They never supply defaults, confer ownership or grant access.
const requirementsFile = "mamela.require.toml"

func (f *pomeFiles) checkRequirements(g *graph.Graph) error {
	if _, err := f.root.Lstat(requirementsFile); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	invalid := func(why string) error {
		return &Error{Stage: StageRequirements, Code: CodeRequirementsInvalid, Message: requirementsFile + ": " + why,
			Hint: "use a regular UTF-8 file with schema = \"mamela-require/v1\" and [[require]] entries giving provider, kind, names and fields"}
	}
	// Use the same rooted, bounded read as contentFrom, with a separate budget.
	reader := *f
	reader.left, reader.max = 64<<10, 64<<10
	text, err := reader.Text(requirementsFile, reader.max)
	if err != nil {
		return invalid(err.Error())
	}
	var config struct {
		Schema string             `toml:"schema"`
		Rules  graph.Requirements `toml:"require"`
	}
	meta, err := toml.Decode(text, &config)
	if err != nil {
		return invalid(err.Error())
	}
	for _, key := range meta.Keys() {
		if !graph.ValidRequirementKey(key) {
			return invalid(fmt.Sprintf("invalid key %q: use lowercase ASCII letters and underscores", key))
		}
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return invalid(fmt.Sprintf("unknown key %q", keys[0]))
	}
	if config.Schema != "mamela-require/v1" || len(config.Rules) == 0 {
		return invalid("expected mamela-require/v1 and at least one rule")
	}
	if err := config.Rules.Validate(); err != nil {
		return invalid(err.Error())
	}
	if what := config.Rules.Missing(g); what != "" {
		return &Error{Stage: StageRequirements, Code: CodeRequiredDeclaration, Message: requirementsFile + " requires " + what + "; planning cannot proceed",
			Hint: "restore the declaration or explicitly review and change the stack's requirements"}
	}
	return nil
}
