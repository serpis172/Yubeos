package addons

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// Custom compose applications (the equivalent of CasaOS' "customized app"): the user pastes a compose file and it goes
// through exactly the same conversion, permission discovery and CheckCompose gate as a store app, so nothing that the
// catalogue rules would refuse can slip in through this door.

// maxCustomCompose bounds the pasted document; a real compose file is a few KiB.
const maxCustomCompose = 256 << 10

// CustomApp validates a pasted compose document and turns it into a store app ready for InstallStore.
func CustomApp(id, title, compose string) (StoreApp, error) {
	compose = strings.TrimSpace(compose)
	if compose == "" {
		return StoreApp{}, bad("the compose document is empty")
	}
	if len(compose) > maxCustomCompose {
		return StoreApp{}, bad("the compose document is larger than %d KiB", maxCustomCompose>>10)
	}
	var doc struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil {
		return StoreApp{}, bad("the compose document is not valid YAML: %v", err)
	}
	if len(doc.Services) == 0 {
		return StoreApp{}, bad("the compose document has no services")
	}
	title = strings.TrimSpace(title)
	id = SanitizeID(id)
	if id == "" {
		id = SanitizeID(title)
	}
	if id == "" {
		return StoreApp{}, bad("the add-on needs an id")
	}
	if title == "" {
		title = id
	}
	app := StoreApp{
		ID: id, Name: title, Title: Loc{EN: title},
		Tagline:     Loc{EN: "Custom compose application"},
		Description: Loc{EN: "Installed from a compose file pasted in Yubeos.", IT: "Installata da un file compose incollato in Yubeos."},
		Category:    "Custom", Version: "0.0.1", Author: "custom", Compose: compose,
	}
	if err := app.Describe(); err != nil {
		return StoreApp{}, err
	}
	return app, nil
}

// ValidateApp applies the checks Prepare runs for one app: a manifest that validates, a compose file that converts and
// the compose permission audit.
func ValidateApp(a StoreApp, base string) error {
	m, err := a.Manifest(base)
	if err != nil {
		return err
	}
	compose, err := a.ComposeFor(base)
	if err != nil {
		return err
	}
	return CheckCompose(m, compose)
}
