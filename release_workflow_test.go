// See LICENSE file in the project root for license information.

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func readReleaseFile(t *testing.T, path string) string {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(payload)
}

func runReleaseCommand(t *testing.T, directory string, name string, args ...string) string {
	t.Helper()
	command := exec.Command(name, args...)
	command.Dir = directory
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("run %s: %v\n%s", name, err, output)
	}
	return string(output)
}

func TestReleaseCandidateRestoresFromDownloadDirectory(t *testing.T) {
	workingDirectory := t.TempDir()
	version := "1.2.3"
	candidateDirectory := filepath.Join(workingDirectory, "source", version)
	if err := os.MkdirAll(candidateDirectory, 0o755); err != nil {
		t.Fatalf("create candidate directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(candidateDirectory, "payload.txt"), []byte("candidate\n"), 0o644); err != nil {
		t.Fatalf("write candidate payload: %v", err)
	}
	manifest := runReleaseCommand(t, candidateDirectory, "shasum", "-a", "256", "payload.txt")
	if err := os.WriteFile(filepath.Join(candidateDirectory, "release-manifest.sha256"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write candidate manifest: %v", err)
	}
	downloadDirectory := filepath.Join(workingDirectory, "download")
	if err := os.MkdirAll(downloadDirectory, 0o755); err != nil {
		t.Fatalf("create download directory: %v", err)
	}
	archiveName := "release-candidate-" + version + ".tar.gz"
	archivePath := filepath.Join(downloadDirectory, archiveName)
	runReleaseCommand(t, workingDirectory, "tar", "-czf", archivePath, "-C", filepath.Join(workingDirectory, "source"), version)
	archiveChecksum := runReleaseCommand(t, downloadDirectory, "shasum", "-a", "256", archiveName)
	if err := os.WriteFile(archivePath+".sha256", []byte(archiveChecksum), 0o644); err != nil {
		t.Fatalf("write archive checksum: %v", err)
	}
	promotionDirectory := filepath.Join(workingDirectory, "promotion")
	if err := os.MkdirAll(promotionDirectory, 0o755); err != nil {
		t.Fatalf("create promotion directory: %v", err)
	}
	restoreScript, err := filepath.Abs(".github/scripts/restore-release-candidate.sh")
	if err != nil {
		t.Fatalf("resolve restore script: %v", err)
	}
	runReleaseCommand(t, promotionDirectory, restoreScript, version, archivePath)
	restoredPayload, err := os.ReadFile(filepath.Join(promotionDirectory, "out", "release-candidate", version, "payload.txt"))
	if err != nil {
		t.Fatalf("read restored payload: %v", err)
	}
	if string(restoredPayload) != "candidate\n" {
		t.Fatalf("unexpected restored payload: %q", restoredPayload)
	}
}

func TestReleaseCandidateDoesNotPublish(t *testing.T) {
	workflow := readReleaseFile(t, ".github/workflows/publish-helm.yml")
	for _, required := range []string{"name: Build release candidate", "actions/upload-artifact@"} {
		if !strings.Contains(workflow, required) {
			t.Errorf("candidate workflow is missing %q", required)
		}
	}
	for _, forbidden := range []string{"workflow_dispatch:", "docker/login-action@", "helm push"} {
		if strings.Contains(workflow, forbidden) {
			t.Errorf("candidate workflow contains publication behavior %q", forbidden)
		}
	}
}

func TestReleasePromotionKeepsPolicySeparateFromCandidate(t *testing.T) {
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Env  map[string]string
				Uses string
				With map[string]string
				Run  string
			}
		}
	}
	body := readReleaseFile(t, ".github/workflows/promote-release.yml")
	if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
		t.Fatal(err)
	}
	// A checkout at the workspace root can remove an earlier policy checkout.
	paths := map[string]string{
		"${{ github.sha }}":                ".promotion-policy",
		"${{ steps.release.outputs.sha }}": ".candidate-source",
	}
	scripts := map[string]string{
		"select-release-by-tag.sh":     ".promotion-policy",
		"promote-module-tag.sh":        ".promotion-policy",
		"restore-release-candidate.sh": ".promotion-policy",
		"publish-docker-image.sh":      ".candidate-source",
		"publish-helm-chart.sh":        ".candidate-source",
	}
	available := map[string]bool{}
	const tagToken = "${{ secrets.RELEASE_PLEASE_TOKEN }}"
	if strings.Count(body, "secrets.RELEASE_PLEASE_TOKEN") != 1 {
		t.Error("only the approved tag writer should use the release credential")
	}
	for _, step := range workflow.Jobs["publish"].Steps {
		if step.Run == "./.promotion-policy/.github/scripts/promote-module-tag.sh" {
			if _, pending := scripts["restore-release-candidate.sh"]; pending || available[".candidate-source"] {
				t.Fatal("tagging must follow verification and precede the candidate checkout")
			}
			if step.Env["GH_TOKEN"] != tagToken {
				t.Error("the approved tag writer must be able to tag a retained commit")
			}
		}
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			path := step.With["path"]
			if path == "" || paths[step.With["ref"]] != path || available[path] {
				t.Fatalf("unexpected promotion checkout %q at %q", step.With["ref"], path)
			}
			available[path] = true
		}
		for script, path := range scripts {
			if strings.Contains(step.Run, "./"+path+"/.github/scripts/"+script) {
				if !available[path] {
					t.Fatalf("%s runs before checkout of %s", script, path)
				}
				delete(scripts, script)
			}
		}
	}
	for script, path := range scripts {
		t.Errorf("missing use of %s from %s", script, path)
	}
}

func TestReleaseDispatchKeepsCandidateIdentity(t *testing.T) {
	workflow := readReleaseFile(t, ".github/workflows/promote-release.yml")
	for _, required := range []string{
		"github.ref == format('refs/heads/{0}', github.event.repository.default_branch) &&",
		"github.event_name == 'workflow_dispatch' &&",
		"github.actor == vars.RELEASE_DISPATCH_ACTOR))",
		"github.triggering_actor == github.actor",
		"CI_ALLOWED_ACTOR: ${{ vars.CI_ALLOWED_ACTOR }}",
	} {
		if !strings.Contains(workflow, required) {
			t.Errorf("promotion workflow is missing %q", required)
		}
	}
}

func TestReleasePromotionIsApprovedAndFinalizedLast(t *testing.T) {
	workflow := readReleaseFile(t, ".github/workflows/promote-release.yml")
	for _, required := range []string{
		"workflow_dispatch:",
		"environment: stable-release",
		"github.ref == format('refs/heads/{0}', github.event.repository.default_branch)",
		"Publish and verify operator image",
		"Publish and verify Helm chart",
		"Publish GitHub release",
	} {
		if !strings.Contains(workflow, required) {
			t.Errorf("promotion workflow is missing %q", required)
		}
	}
	chart := strings.Index(workflow, "Publish and verify Helm chart")
	githubRelease := strings.Index(workflow, "Publish GitHub release")
	if chart == -1 || githubRelease <= chart {
		t.Fatal("GitHub release can become public before package verification")
	}
}

func TestReleasePleaseDefersModuleTagUntilPromotion(t *testing.T) {
	payload, err := os.ReadFile("release-please-config.json")
	if err != nil {
		t.Fatalf("read release-please config: %v", err)
	}
	var config struct {
		Packages map[string]struct {
			Draft            bool `json:"draft"`
			ForceTagCreation bool `json:"force-tag-creation"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(payload, &config); err != nil {
		t.Fatalf("parse release-please config: %v", err)
	}
	root := config.Packages["."]
	if !root.Draft || root.ForceTagCreation {
		t.Fatalf("release-please must leave the Go module version untagged: %#v", root)
	}
	builder := readReleaseFile(t, ".github/workflows/publish-helm.yml")
	if !strings.Contains(builder, "      - \"candidate-v*\"") || strings.Contains(builder, "      - \"v*\"") {
		t.Fatal("only candidate tags should trigger an image build")
	}
	release := readReleaseFile(t, ".github/workflows/release-please.yml")
	if !strings.Contains(release, "refs/tags/candidate-$RELEASE_TAG") {
		t.Fatal("the candidate must use a separate tag")
	}
	promotion := readReleaseFile(t, ".github/workflows/promote-release.yml")
	for _, check := range []string{"target_commitish", "ref: ${{ steps.release.outputs.sha }}", "branch=\"$SOURCE_TAG\"", "head_sha ==", "promote-module-tag.sh"} {
		if !strings.Contains(promotion, check) {
			t.Errorf("missing candidate binding: %s", check)
		}
	}
}
