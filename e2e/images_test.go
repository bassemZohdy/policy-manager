package e2e

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// An image is built from the directories its Dockerfile copies. A package
// that a binary starts to import and its Dockerfile does not copy breaks
// the image build, and nothing else notices: no test here runs Docker.
func TestDockerfilesCopyWhatTheBinariesImport(t *testing.T) {
	const module = "github.com/bassemZohdy/policy-manager/"
	for dockerfile, command := range map[string]string{
		"../verdict/Dockerfile":     "./verdict/cmd/verdict",
		"../studio-api/Dockerfile":  "./studio-api/cmd/studio",
		"../mirror/Dockerfile":      "./mirror/cmd/mirror",
		"../operator/Dockerfile":    "./operator/cmd/operator",
		"../deploy/demo/Dockerfile": "./deploy/demo/cmd/pmdemo",
	} {
		text, err := os.ReadFile(dockerfile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(text), " "+command) {
			t.Errorf("%s does not build %s", dockerfile, command)
		}
		copied := map[string]bool{}
		for _, m := range regexp.MustCompile(`(?m)^COPY ([a-z][a-z0-9/-]*) \./`).FindAllStringSubmatch(string(text), -1) {
			copied[m[1]] = true
		}
		list := exec.Command("go", "list", "-deps", command)
		list.Dir = ".."
		out, err := list.Output()
		if err != nil {
			t.Fatalf("go list %s: %v", command, err)
		}
		for _, pkg := range strings.Fields(string(out)) {
			dir, ours := strings.CutPrefix(pkg, module)
			if !ours {
				continue
			}
			covered := false
			for c := range copied {
				covered = covered || dir == c || strings.HasPrefix(dir, c+"/")
			}
			if !covered {
				t.Errorf("%s: %s imports %s, which the Dockerfile does not copy", dockerfile, command, dir)
			}
		}
	}
}
