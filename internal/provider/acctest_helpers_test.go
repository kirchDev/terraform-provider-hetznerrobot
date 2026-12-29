package provider

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// testAccProtoV6ProviderFactories wires the in-process provider for the
// terraform-plugin-testing harness.
func testAccProtoV6ProviderFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"hetznerrobot": providerserver.NewProtocol6WithError(New("test")()),
	}
}

// accEnv prepares the acceptance environment shared by the mock and the live
// tests.
func accEnv(t *testing.T) {
	t.Helper()
	const tofuHost = "registry.opentofu.org"
	host := os.Getenv("TF_ACC_PROVIDER_HOST")
	cli := os.Getenv("TF_ACC_TERRAFORM_PATH")

	// Prefer OpenTofu on PATH in CI unless the caller chose a CLI or another registry.
	if cli == "" && os.Getenv("TF_ACC_TERRAFORM_VERSION") == "" &&
		(host == "" || strings.TrimSuffix(host, "/") == tofuHost) {
		if tofu, err := exec.LookPath("tofu"); err == nil {
			cli, err = filepath.Abs(tofu)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("TF_ACC_TERRAFORM_PATH", cli)
		}
	}

	// Import steps with their own config resolve bare provider names at the
	// CLI's registry. The harness defaults to Terraform's registry.
	bin := strings.ToLower(filepath.Base(cli))
	if host == "" && (strings.HasPrefix(bin, "tofu") || strings.HasPrefix(bin, "opentofu")) {
		t.Setenv("TF_ACC_PROVIDER_HOST", tofuHost)
	}
	if os.Getenv("TF_ACC_PROVIDER_NAMESPACE") == "" {
		t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "hashicorp")
	}
}

// terraformState shortens the state type in CheckDestroy functions.
type terraformState = terraform.State

// stateAttr builds an import id from an attribute of a resource in state —
// for ids only Robot knows (fingerprints, generated numbers).
func stateAttr(addr, attr string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[addr]
		if !ok {
			return "", fmt.Errorf("%s not in state", addr)
		}
		return rs.Primary.Attributes[attr], nil
	}
}

// stateAttrs joins several attributes of a resource with "/" into an import id.
func stateAttrs(addr string, attrs ...string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[addr]
		if !ok {
			return "", fmt.Errorf("%s not in state", addr)
		}
		parts := make([]string, len(attrs))
		for i, a := range attrs {
			parts[i] = rs.Primary.Attributes[a]
		}
		return strings.Join(parts, "/"), nil
	}
}

func TestProviderCLI(t *testing.T) {
	// LookPath only needs executable files. No CLI is run.
	stub := func(name string) string {
		t.Helper()
		if runtime.GOOS == "windows" {
			t.Setenv("PATHEXT", ".EXE")
			name += ".exe"
		}
		bin := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(bin, nil, 0o700); err != nil {
			t.Fatal(err)
		}
		return bin
	}
	tf, tofu, wrapper := stub("terraform"), stub("tofu"), stub("wrapper")
	both := filepath.Dir(tf) + string(os.PathListSeparator) + filepath.Dir(tofu)
	const tfHost = "registry.terraform.io"
	const tofuHost = "registry.opentofu.org"
	type env struct{ path, version, host, namespace string }
	for _, tc := range []struct {
		name, search string
		set, want    env
	}{
		{"both", both, env{}, env{tofu, "", tofuHost, "hashicorp"}},
		{"only OpenTofu", filepath.Dir(tofu), env{}, env{tofu, "", tofuHost, "hashicorp"}},
		{"only Terraform", filepath.Dir(tf), env{}, env{namespace: "hashicorp"}},
		{"Terraform path", both, env{path: tf}, env{tf, "", "", "hashicorp"}},
		{"OpenTofu path", both, env{path: tofu}, env{tofu, "", tofuHost, "hashicorp"}},
		{"Terraform version", both, env{version: "1.17.3"}, env{"", "1.17.3", "", "hashicorp"}},
		{"Terraform host", both, env{host: tfHost}, env{"", "", tfHost, "hashicorp"}},
		{"Terraform host with slash", both, env{host: tfHost + "/"}, env{"", "", tfHost + "/", "hashicorp"}},
		{"Terraform host without Terraform", filepath.Dir(tofu), env{host: tfHost}, env{"", "", tfHost, "hashicorp"}},
		{"OpenTofu host with slash", both, env{host: tofuHost + "/"}, env{tofu, "", tofuHost + "/", "hashicorp"}},
		{"other host", both, env{host: "registry.example.com"}, env{"", "", "registry.example.com", "hashicorp"}},
		{"only wrapper", filepath.Dir(wrapper), env{}, env{namespace: "hashicorp"}},
		{"explicit wrapper", both, env{path: wrapper, host: tofuHost, namespace: "example"}, env{wrapper, "", tofuHost, "example"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.search)
			t.Setenv("TF_ACC_TERRAFORM_PATH", tc.set.path)
			t.Setenv("TF_ACC_TERRAFORM_VERSION", tc.set.version)
			t.Setenv("TF_ACC_PROVIDER_HOST", tc.set.host)
			t.Setenv("TF_ACC_PROVIDER_NAMESPACE", tc.set.namespace)
			accEnv(t)
			got := env{
				os.Getenv("TF_ACC_TERRAFORM_PATH"),
				os.Getenv("TF_ACC_TERRAFORM_VERSION"),
				os.Getenv("TF_ACC_PROVIDER_HOST"),
				os.Getenv("TF_ACC_PROVIDER_NAMESPACE"),
			}
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
