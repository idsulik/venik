package rules

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/idsulik/venik/internal/suggest"
	st "github.com/idsulik/venik/internal/suggest/suggesttest"
)

func TestUnrealRules(t *testing.T) {
	env := st.Env(t, nil)
	root := env.Path("~/Development")
	project := root + "/Games/My Game"
	env.ProjectRoots = []string{root, project}
	common := env.Path("~/Library/Application Support/Epic/UnrealEngine/Common")
	for _, file := range []string{
		project + "/Game.uproject", project + "/Intermediate/build", project + "/DerivedDataCache/cache",
		project + "/Content/map", project + "/Saved/Autosaves/map", root + "/Other/Intermediate/file",
		root + "/Engine/DerivedDataCache/file", root + "/.claude/Game/Game.uproject", root + "/.claude/Game/Intermediate/file",
		common + "/Zen/Data/cas/blob", common + "/Zen/Install/zenserver", common + "/DerivedDataCache/cache",
		root + "/Linked/Game.uproject",
	} {
		st.File(t, file, 2048)
	}
	if err := os.Symlink(project+"/Content", root+"/Linked/Intermediate"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		project + "/Intermediate":     "unreal-intermediate",
		project + "/DerivedDataCache": "unreal-derived-data-cache",
		common + "/DerivedDataCache":  "unreal-derived-data-cache",
		common + "/Zen/Data":          "unreal-zen-storage",
	}
	all := All()
	for _, r := range suggest.BuiltinRules() {
		all = append(all, r)
	}
	for _, r := range all {
		if !strings.HasPrefix(r.ID(), "unreal-") {
			continue
		}
		got, err := r.Check(context.Background(), env)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range got {
			if len(s.Paths) != 1 || want[s.Paths[0]] != r.ID() || s.Safety != suggest.Review || len(s.Commands) != 0 {
				t.Fatalf("unexpected %s suggestion: %+v", r.ID(), s)
			}
			delete(want, s.Paths[0])
		}
		env.MinSize = 1 << 30
		if len(check(t, r, env)) != 0 {
			t.Errorf("%s ignored minimum size", r.ID())
		}
		env.MinSize = 1
	}
	if len(want) != 0 {
		t.Errorf("missing suggestions: %v", want)
	}
}
