package extension

import (
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// TestCommandSideEffects pins that a command's side effects are the traits its
// loaded jobs declare and nothing else: the core gives publish and deploy no
// side effect of their own.
func TestCommandSideEffects(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "extension-manifests", "side-effects-come-only-from-loaded-jobs")
	job := func(effects string) *extensionmodel.JobDefinition {
		return &extensionmodel.JobDefinition{Traits: extensionmodel.CommandTraits{SideEffects: effects}}
	}
	release := &extensionmodel.ExtensionDescription{Name: "@test/release", Jobs: map[string]*extensionmodel.JobDefinition{
		"release":  job(extensionmodel.SideEffectsRegistry),
		"converge": job(extensionmodel.SideEffectsCloud),
		"publish":  {Traits: extensionmodel.CommandTraits{InjectPublishChannels: true}},
		"ship":     job(""),
	}}
	mirror := &extensionmodel.ExtensionDescription{Name: "@test/mirror", Jobs: map[string]*extensionmodel.JobDefinition{
		"ship":    job(extensionmodel.SideEffectsRegistry),
		"release": job(extensionmodel.SideEffectsCloud),
		"deploy":  job(extensionmodel.SideEffectsRegistry),
	}}
	again := &extensionmodel.ExtensionDescription{Name: "@test/again", Jobs: map[string]*extensionmodel.JobDefinition{
		"publish": job(extensionmodel.SideEffectsRegistry),
		"ship":    job(extensionmodel.SideEffectsRegistry),
	}}
	loaded := []*extensionmodel.ExtensionDescription{nil, release, mirror}
	for _, tc := range []struct {
		name       string
		extensions []*extensionmodel.ExtensionDescription
		command    string
		want       []string
	}{
		{name: "a verb of its own declaring registry", extensions: []*extensionmodel.ExtensionDescription{release}, command: "release", want: []string{extensionmodel.SideEffectsRegistry}},
		{name: "a verb of its own declaring cloud", extensions: loaded, command: "converge", want: []string{extensionmodel.SideEffectsCloud}},
		{name: "a step of that verb", extensions: []*extensionmodel.ExtensionDescription{release}, command: "release~upload", want: []string{extensionmodel.SideEffectsRegistry}},
		{name: "publish declared with no side effect has none", extensions: loaded, command: "publish"},
		{name: "deploy declared with registry has registry only", extensions: loaded, command: "deploy", want: []string{extensionmodel.SideEffectsRegistry}},
		{name: "every extension that declares the command counts", extensions: loaded, command: "release", want: []string{extensionmodel.SideEffectsCloud, extensionmodel.SideEffectsRegistry}},
		{name: "one side effect among declarations of none", extensions: loaded, command: "ship", want: []string{extensionmodel.SideEffectsRegistry}},
		{name: "publish declaring registry counts it once", extensions: []*extensionmodel.ExtensionDescription{again}, command: "publish", want: []string{extensionmodel.SideEffectsRegistry}},
		{name: "two extensions declaring one side effect count it once", extensions: []*extensionmodel.ExtensionDescription{mirror, again}, command: "ship", want: []string{extensionmodel.SideEffectsRegistry}},
		{name: "publish no extension declares", extensions: []*extensionmodel.ExtensionDescription{mirror}, command: "publish"},
		{name: "deploy with no extension loaded", command: "deploy"},
		{name: "build with no extension loaded", command: "build"},
		{name: "an unknown verb with no extension loaded", command: "release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := CommandSideEffects(tc.extensions, tc.command); !slices.Equal(got, tc.want) {
				t.Fatalf("CommandSideEffects(%q) = %q, want %q", tc.command, got, tc.want)
			}
		})
	}
}
