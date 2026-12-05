package settings

import (
	"fmt"
)

type Source string

const (
	SourceFlag    Source = "flag"
	SourceFile    Source = "global config"
	SourceDefault Source = "default"
)

func envSource(name string) Source { return Source("env " + name) }

// Value is one resolved setting.
type Value struct {
	Raw    string
	Source Source
}

// Effective is the resolved value of every key.
type Effective map[string]Value

// Resolve merges layers: flag > env > local > project > profile > parents > global > default.
// The profile key skips the profile layer (a profile cannot choose itself).
// An empty string counts as unset in every layer. Stored named providers are
// exposed as "providers.<name>.base_url" keys for Build (local > project > global).
func Resolve(flags map[string]string, env func(string) string, layers Layers) Effective {
	out := Effective{}
	for _, k := range Keys {
		switch {
		case flags[k.Name] != "":
			out[k.Name] = Value{flags[k.Name], SourceFlag}
		case env(k.EnvName()) != "":
			out[k.Name] = Value{env(k.EnvName()), envSource(k.EnvName())}
		default:
			var profile []candidate
			if k.Name != "profile" {
				profile = layers.profileValues(k.Name)
			}
			raw, src := pick(layers.Local.Values[k.Name], layers.Project.Values[k.Name], profile, layers.Global.Values[k.Name])
			if raw == "" {
				out[k.Name] = Value{k.Default, SourceDefault}
			} else {
				out[k.Name] = Value{raw, src}
			}
		}
	}
	// Providers: overlay global → profile → project → local so the most specific wins.
	type pe struct {
		url string
		src Source
	}
	providers := map[string]pe{}
	for name, p := range layers.Global.Providers {
		providers[name] = pe{p.BaseURL, SourceFile}
	}
	for name, p := range layers.Profile.Providers {
		providers[name] = pe{p.BaseURL, ProfileSource(layers.ProfileName)}
	}
	for name, p := range layers.Project.Providers {
		providers[name] = pe{p.BaseURL, SourceProject}
	}
	for name, p := range layers.Local.Providers {
		providers[name] = pe{p.BaseURL, SourceLocal}
	}
	for name, p := range providers {
		out[providersPrefix+name+baseURLSuffix] = Value{p.url, p.src}
	}
	return out
}

// SessionApprove is the approve level for a chat / jas run session.
// When web_tools is enabled and approve is still the built-in default
// (never), it rises to shell so prompt injection from fetched pages cannot
// drive shell silently (design §11). An explicit never from flag, env, or
// any config layer is preserved.
func (e Effective) SessionApprove() string {
	approve := e["approve"].Raw
	if e["web_tools"].Raw == "true" && e["approve"].Source == SourceDefault {
		return "shell"
	}
	return approve
}

// Validate checks every non-default value, naming the key and its source.
func (e Effective) Validate() error {
	for _, k := range Keys {
		v := e[k.Name]
		if v.Source == SourceDefault || k.Validate == nil {
			continue
		}
		if err := k.Validate(v.Raw); err != nil {
			return fmt.Errorf("invalid %s (%s): %w", k.Name, v.Source, err)
		}
	}
	return nil
}
