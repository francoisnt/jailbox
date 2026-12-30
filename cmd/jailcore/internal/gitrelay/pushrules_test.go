package gitrelay

import (
	"context"
	"strings"
	"testing"
)

func TestRefUpdateRules(t *testing.T) {
	f := newHistoryFixture(t)
	base := f.commit(map[string]string{"file": "base"})
	advanced := f.commit(map[string]string{"file": "advanced"}, base)
	diverged := f.commit(map[string]string{"file": "diverged"}, base)
	zero := strings.Repeat("0", len(base))
	for _, test := range []struct {
		name   string
		update RefUpdate
		allow  PushAllow
		want   string
	}{
		{"fast forward", RefUpdate{"refs/heads/main", base, advanced}, PushAllow{}, ""},
		{"default forced", RefUpdate{"refs/heads/main", advanced, diverged}, PushAllow{}, ""},
		{"nondefault forced", RefUpdate{"refs/heads/topic", advanced, diverged}, PushAllow{}, ""},
		{"new default", RefUpdate{"refs/heads/main", zero, base}, PushAllow{}, ""},
		{"new branch", RefUpdate{"refs/heads/topic", zero, base}, PushAllow{}, ""},
		{"delete", RefUpdate{"refs/heads/topic", base, zero}, PushAllow{}, "GIT_RELAY_ALLOW=delete"},
		{"allow delete", RefUpdate{"refs/heads/topic", base, zero}, PushAllow{Delete: true}, ""},
		{"tag", RefUpdate{"refs/tags/v1", zero, base}, PushAllow{}, "GIT_RELAY_ALLOW=tags"},
		{"allow tag", RefUpdate{"refs/tags/v1", zero, base}, PushAllow{Tags: true}, ""},
		{"tag deletion", RefUpdate{"refs/tags/v1", base, zero}, PushAllow{Delete: true}, "GIT_RELAY_ALLOW=tags"},
		{"allow tag deletion", RefUpdate{"refs/tags/v1", base, zero}, PushAllow{Tags: true}, ""},
		{"other ref", RefUpdate{"refs/notes/test", zero, base}, PushAllow{Delete: true, Tags: true}, "only branch and tag"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reason, err := RefusalReason(context.Background(), f.git, f.repo, test.update, test.allow)
			if err != nil {
				t.Fatal(err)
			}
			if test.want == "" && reason != "" || test.want != "" && !strings.Contains(reason, test.want) {
				t.Errorf("reason = %q, want %q", reason, test.want)
			}
		})
	}
	for _, update := range []RefUpdate{
		{"refs/heads/main", "HEAD", base},
		{"refs/heads/main", zero, zero},
		{"refs/heads/invalid..name", zero, base},
	} {
		if reason, err := RefusalReason(context.Background(), f.git, f.repo, update, PushAllow{}); err == nil || reason != "" {
			t.Errorf("invalid update returned reason=%q, err=%v", reason, err)
		}
	}
	// Only the publication check needs ancestry. Missing history must
	// still block a push, including one to the default branch.
	missing := pushCommand{RefUpdate: RefUpdate{"refs/heads/main", strings.Repeat("f", 40), base}}
	if reason, _ := newHistoryCheck(t.Context(), f.git, f.repo, LaunchManifest{RootWritable: true}.policy(), nil).checkProposed(missing, []string{base}); reason == "" {
		t.Fatal("could not establish ancestry but accepted update")
	}
	if refs := f.run("", "for-each-ref"); refs != "" {
		t.Errorf("checking rules modified repository refs: %q", refs)
	}
}
