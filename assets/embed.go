// Package assets embeds the interface theme definitions so the binary renders
// even when theme files are missing from /usr/share.
package assets

import "embed"

//go:embed themes/*.json
var themeFS embed.FS

// ThemeJSON returns the JSON definition for a named theme.
func ThemeJSON(name string) ([]byte, error) {
	return themeFS.ReadFile("themes/" + name + ".json")
}
