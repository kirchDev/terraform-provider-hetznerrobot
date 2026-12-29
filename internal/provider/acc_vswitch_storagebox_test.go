package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func TestAccMockVSwitch(t *testing.T) {
	m := newMockRobot(t)
	cfg := func(name string, vlan int, servers string) string {
		return fmt.Sprintf(`
resource "hetznerrobot_vswitch" "v" {
  name    = %q
  vlan    = %d
  servers = %s
}
data "hetznerrobot_vswitch" "one" {
  id = hetznerrobot_vswitch.v.id
}
data "hetznerrobot_vswitches" "all" {
  depends_on = [hetznerrobot_vswitch.v]
}`, name, vlan, servers)
	}
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg("tf-acc", 4000, "[321]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("hetznerrobot_vswitch.v", "id"),
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "servers.#", "1"),
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "server_details.0.status", "ready"),
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "server_details.0.server_ip", fxServer1IP),
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "cancellation_date", "now"),
					resource.TestCheckResourceAttr("data.hetznerrobot_vswitch.one", "servers.#", "1"),
					resource.TestCheckResourceAttr("data.hetznerrobot_vswitches.all", "vswitches.#", "1"),
					resource.TestCheckResourceAttr("data.hetznerrobot_vswitches.all", "vswitches.0.vlan", "4000"),
					func(s *terraformState) error {
						id = s.RootModule().Resources["hetznerrobot_vswitch.v"].Primary.Attributes["id"]
						return nil
					},
				),
			},
			{
				Config: cfg("tf-acc-renamed", 4001, "[321, 421]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "name", "tf-acc-renamed"),
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "vlan", "4001"),
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "servers.#", "2"),
					resource.TestCheckResourceAttr("data.hetznerrobot_vswitch.one", "server_details.#", "2"),
				),
			},
			{
				Config: cfg("tf-acc-renamed", 4001, "[421]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "servers.#", "1"),
					resource.TestCheckTypeSetElemAttr("hetznerrobot_vswitch.v", "servers.*", "421"),
				),
			},
			// Remove and attach in the same update, then explicitly clear the set.
			{
				Config: cfg("tf-acc-renamed", 4001, "[321]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "servers.#", "1"),
					resource.TestCheckTypeSetElemAttr("hetznerrobot_vswitch.v", "servers.*", "321"),
				),
			},
			{
				Config: cfg("tf-acc-renamed", 4001, "[]"),
				Check:  resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "servers.#", "0"),
			},
			{
				ResourceName:            "hetznerrobot_vswitch.v",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"cancellation_date"},
			},
		},
		CheckDestroy: func(_ *terraformState) error {
			v, ok := m.get("vswitch", id)
			if !ok || v["cancelled"] != true {
				return fmt.Errorf("vSwitch %s was not cancelled on destroy", id)
			}
			return nil
		},
	})
}

// TestAccMockVSwitchServersUnmanaged leaves servers out: servers attached
// elsewhere must not plan a change.
func TestAccMockVSwitchServersUnmanaged(t *testing.T) {
	m := newMockRobot(t)
	cfg := `
resource "hetznerrobot_vswitch" "v" {
  name = "unmanaged"
  vlan = 4010
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg, Check: resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "servers.#", "0")},
			{
				PreConfig: func() {
					m.mu.Lock()
					defer m.mu.Unlock()
					for _, v := range m.list("vswitch", nil) {
						v["server"] = []map[string]any{{"server_ip": fxServer2IP, "server_ipv6_net": fxServer2V6, "server_number": int64(421), "status": "ready"}}
					}
				},
				Config: cfg,
				Check:  resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "servers.#", "1"),
			},
			{
				PreConfig: func() {
					m.mu.Lock()
					defer m.mu.Unlock()
					for _, v := range m.list("vswitch", nil) {
						v["server"].([]map[string]any)[0]["status"] = "failed"
					}
				},
				Config: strings.Replace(cfg, "unmanaged", "renamed", 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "name", "renamed"),
					resource.TestCheckResourceAttr("hetznerrobot_vswitch.v", "server_details.0.status", "failed"),
				),
			},
		},
	})
}

func TestAccMockStorageBox(t *testing.T) {
	m := newMockRobot(t)
	cfg := func(name string, samba bool, password string) string {
		pw := ""
		if password != "" {
			pw = fmt.Sprintf("password = %q", password)
		}
		return fmt.Sprintf(`
resource "hetznerrobot_storagebox" "b" {
  id    = 123456
  name  = %q
  samba = %t
  %s
}
data "hetznerrobot_storagebox" "one" {
  id         = hetznerrobot_storagebox.b.id
}
data "hetznerrobot_storageboxes" "all" {}
data "hetznerrobot_storageboxes" "server1" { linked_server = 321 }
data "hetznerrobot_storageboxes" "server2" {
  linked_server = 421
}`, name, samba, pw)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg("backup", true, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_storagebox.b", "samba", "true"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox.b", "ssh", "true"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox.b", "login", "u12345"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox.b", "linked_server", "321"),
					resource.TestCheckNoResourceAttr("hetznerrobot_storagebox.b", "password"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storagebox.one", "name", "backup"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storageboxes.all", "storageboxes.#", "1"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storageboxes.server1", "storageboxes.#", "1"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storageboxes.server1", "storageboxes.0.id", fxStorageBox),
					resource.TestCheckResourceAttr("data.hetznerrobot_storageboxes.server1", "storageboxes.0.linked_server", "321"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storageboxes.server2", "storageboxes.#", "0"),
				),
			},
			{
				Config: cfg("backup-renamed", false, "Sup3r-Secret-Pw"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_storagebox.b", "name", "backup-renamed"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox.b", "samba", "false"),
					func(_ *terraformState) error {
						if b, _ := m.get("storagebox", fxStorageBox); b["_password"] != "Sup3r-Secret-Pw" {
							return fmt.Errorf("password not applied: %v", b["_password"])
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "hetznerrobot_storagebox.b",
				ImportState:             true,
				ImportStateId:           fxStorageBox,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password"},
			},
		},
		// Destroy only forgets the box.
		CheckDestroy: func(_ *terraformState) error {
			if _, ok := m.get("storagebox", fxStorageBox); !ok {
				return fmt.Errorf("Storage Box disappeared on destroy")
			}
			return nil
		},
	})
}

func TestAccMockStorageBoxRejectsWeakPassword(t *testing.T) {
	newMockRobot(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: `
resource "hetznerrobot_storagebox" "b" {
  id       = 123456
  password = "short"
}`,
			ExpectError: regexp.MustCompile(`STORAGEBOX_INVALID_PASSWORD`),
		}},
	})
}

func TestAccMockStorageBoxSnapshot(t *testing.T) {
	m := newMockRobot(t)
	cfg := func(comment string) string {
		c := ""
		if comment != "" {
			c = fmt.Sprintf("comment = %q", comment)
		}
		return fmt.Sprintf(`
resource "hetznerrobot_storagebox_snapshot" "s" {
  storagebox_id = 123456
  %s
}
data "hetznerrobot_storagebox_snapshots" "all" {
  storagebox_id = 123456
  depends_on    = [hetznerrobot_storagebox_snapshot.s]
}`, c)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg("before upgrade"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("hetznerrobot_storagebox_snapshot.s", "name"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot.s", "comment", "before upgrade"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot.s", "automatic", "false"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot.s", "filesystem_size", "500"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storagebox_snapshots.all", "snapshots.#", "1"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storagebox_snapshots.all", "snapshots.0.comment", "before upgrade"),
				),
			},
			{
				Config: cfg("after upgrade"),
				Check:  resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot.s", "comment", "after upgrade"),
			},
			{
				Config: cfg(""),
				Check:  resource.TestCheckNoResourceAttr("hetznerrobot_storagebox_snapshot.s", "comment"),
			},
			{
				ResourceName:                         "hetznerrobot_storagebox_snapshot.s",
				ImportState:                          true,
				ImportStateIdFunc:                    stateAttrs("hetznerrobot_storagebox_snapshot.s", "storagebox_id", "name"),
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
			},
		},
		CheckDestroy: func(_ *terraformState) error {
			if n := len(m.list("sbsnapshot", nil)); n != 0 {
				return fmt.Errorf("%d snapshots left after destroy", n)
			}
			return nil
		},
	})
}

func TestAccMockStorageBoxSnapshotPlan(t *testing.T) {
	m := newMockRobot(t)
	cfg := func(body string) string {
		return fmt.Sprintf(`
resource "hetznerrobot_storagebox_snapshot_plan" "p" {
  storagebox_id = 123456
  %s
}
data "hetznerrobot_storagebox_snapshot_plan" "p" {
  storagebox_id = hetznerrobot_storagebox_snapshot_plan.p.storagebox_id
}`, body)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg(`status = "disabled"
  minute = 5`),
				ExpectError: regexp.MustCompile(`Schedule on a disabled snapshot plan`),
			},
			{
				Config:      cfg(`status = "enabled"`),
				ExpectError: regexp.MustCompile(`Missing snapshot plan minute`),
			},
			{
				Config: cfg(`status        = "enabled"
  minute        = 30
  hour          = 3
  max_snapshots = 7`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot_plan.p", "status", "enabled"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot_plan.p", "hour", "3"),
					resource.TestCheckNoResourceAttr("hetznerrobot_storagebox_snapshot_plan.p", "day_of_week"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storagebox_snapshot_plan.p", "max_snapshots", "7"),
				),
			},
			{
				Config: cfg(`status      = "enabled"
  minute      = 0
  hour        = 4
  day_of_week = 7`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot_plan.p", "day_of_week", "7"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot_plan.p", "minute", "0"),
					// Left out, max_snapshots keeps the value Robot holds.
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_snapshot_plan.p", "max_snapshots", "7"),
				),
			},
			{
				ResourceName:                         "hetznerrobot_storagebox_snapshot_plan.p",
				ImportState:                          true,
				ImportStateId:                        fxStorageBox,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "storagebox_id",
			},
		},
		CheckDestroy: func(_ *terraformState) error {
			if p, _ := m.get("sbplan", fxStorageBox); p["status"] != "disabled" {
				return fmt.Errorf("snapshot plan still %v after destroy", p["status"])
			}
			return nil
		},
	})
}

func TestAccMockStorageBoxSubaccount(t *testing.T) {
	m := newMockRobot(t)
	cfg := func(dir string, readonly bool, password string) string {
		pw := ""
		if password != "" {
			pw = fmt.Sprintf("password = %q", password)
		}
		return fmt.Sprintf(`
resource "hetznerrobot_storagebox_subaccount" "s" {
  storagebox_id  = 123456
  home_directory = %q
  ssh            = true
  readonly       = %t
  comment        = "tf-acc"
  %s
}
data "hetznerrobot_storagebox_subaccounts" "all" {
  storagebox_id = 123456
  depends_on    = [hetznerrobot_storagebox_subaccount.s]
}`, dir, readonly, pw)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg("backups", false, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "username", "u12345-sub1"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "password", "GeneratedPassw0rd!"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "ssh", "true"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "samba", "false"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "account_id", "u12345"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storagebox_subaccounts.all", "subaccounts.#", "1"),
					resource.TestCheckResourceAttr("data.hetznerrobot_storagebox_subaccounts.all", "subaccounts.0.home_directory", "backups"),
				),
			},
			{
				Config: cfg("backups/db", true, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "home_directory", "backups/db"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "readonly", "true"),
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "password", "GeneratedPassw0rd!"),
				),
			},
			{
				Config: cfg("backups/db", true, "An0ther-Secret-Pw"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hetznerrobot_storagebox_subaccount.s", "password", "An0ther-Secret-Pw"),
					func(_ *terraformState) error {
						if s, _ := m.get("sbsub", fxStorageBox+"/u12345-sub1"); s["_password"] != "An0ther-Secret-Pw" {
							return fmt.Errorf("password not applied: %v", s["_password"])
						}
						return nil
					},
				),
			},
			{
				ResourceName:                         "hetznerrobot_storagebox_subaccount.s",
				ImportState:                          true,
				ImportStateId:                        fxStorageBox + "/u12345-sub1",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "username",
				ImportStateVerifyIgnore:              []string{"password"},
			},
		},
		CheckDestroy: func(_ *terraformState) error {
			if n := len(m.list("sbsub", nil)); n != 0 {
				return fmt.Errorf("%d sub-accounts left after destroy", n)
			}
			return nil
		},
	})
}

func TestAccMockVSwitchServer(t *testing.T) {
	m := newMockRobot(t)
	const addr = "hetznerrobot_vswitch_server.web"
	const config = `
resource "hetznerrobot_vswitch_server" "web" {
  vswitch_id = 4321
  server_number = 321
}
data "hetznerrobot_vswitch" "shared" {
  id = 4321
  depends_on = [hetznerrobot_vswitch_server.web]
}`
	other := map[string]any{"server_number": int64(421), "server_ip": fxServer2IP, "status": "failed"}
	v := map[string]any{"id": int64(4321), "name": "shared", "vlan": int64(4000), "cancelled": false,
		"server": []map[string]any{other}}
	m.put("vswitch", "4321", v)
	check := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(addr, "vswitch_id", "4321"),
		resource.TestCheckResourceAttr(addr, "server_number", "321"),
		resource.TestCheckResourceAttr(addr, "server_ip", fxServer1IP),
		resource.TestCheckResourceAttr(addr, "server_ipv6_net", fxServer1V6),
		resource.TestCheckResourceAttr(addr, "status", "ready"),
		resource.TestCheckResourceAttr("data.hetznerrobot_vswitch.shared", "servers.#", "2"),
	)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config, Check: check},
			{ResourceName: addr, ImportState: true, ImportStateId: "4321/321", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "server_number"},
			{Config: config, PlanOnly: true},
			{PreConfig: func() {
				m.mu.Lock()
				defer m.mu.Unlock()
				v["server"] = []map[string]any{other}
			}, Config: config, Check: check},
			{Config: `resource "hetznerrobot_vswitch_server" "web" {
				vswitch_id=4321
				server_number=421
			}`, ExpectError: regexp.MustCompile("Server already attached to vSwitch")},
		},
		CheckDestroy: func(_ *terraformState) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			servers := v["server"].([]map[string]any)
			if v["cancelled"] != false || len(servers) != 1 || servers[0]["server_number"] != int64(421) {
				return fmt.Errorf("unexpected vSwitch after detach: %v", v)
			}
			return nil
		},
	})
}

func TestAccMockVSwitchServerWithParent(t *testing.T) {
	m := newMockRobot(t)
	cfg := func(name string) string {
		return fmt.Sprintf(`
resource "hetznerrobot_vswitch" "parent" {
  name = %q
  vlan = 4000
}
resource "hetznerrobot_vswitch_server" "member" {
  vswitch_id = hetznerrobot_vswitch.parent.id
  server_number = 321
}`, name)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg("parent")},
			{Config: cfg("renamed"), Check: resource.TestCheckResourceAttr("hetznerrobot_vswitch.parent", "server_details.0.server_number", "321")},
			{Config: cfg("renamed"), PlanOnly: true},
			// OpenTofu detaches the member before updating the parent.
			{Config: `resource "hetznerrobot_vswitch" "parent" {
  name = "alone"
  vlan = 4000
}`, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("hetznerrobot_vswitch.parent", "servers.#", "0"),
				resource.TestCheckResourceAttr("hetznerrobot_vswitch.parent", "name", "alone"),
			)},
		},
	})
	var writes []string
	for _, req := range m.requests {
		if strings.HasSuffix(req, "/server") {
			writes = append(writes, req)
		}
	}
	if len(writes) != 2 || !strings.HasPrefix(writes[0], "POST ") || !strings.HasPrefix(writes[1], "DELETE ") {
		t.Errorf("unexpected membership writes: %v", writes)
	}
}

const vswitchParent = `
resource "hetznerrobot_vswitch" "parent" {
  name = "shared"
  vlan = 4000
}`

const vswitchWithSet = `
resource "hetznerrobot_vswitch" "parent" {
  name    = "shared"
  vlan    = 4000
  servers = [321]
}`

const vswitchWithMember = vswitchParent + `
resource "hetznerrobot_vswitch_server" "member" {
  vswitch_id    = hetznerrobot_vswitch.parent.id
  server_number = 321
}`

// Simulate an external join between saving the plan and applying it.
type joinAfterVSwitchPlan struct{ m *mockRobot }

func (c joinAfterVSwitchPlan) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	rows := c.m.list("vswitch", nil)
	if len(rows) != 1 {
		resp.Error = fmt.Errorf("expected one vSwitch, got %d", len(rows))
		return
	}
	v := rows[0]
	v["server"] = append(v["server"].([]map[string]any), map[string]any{
		"server_number": int64(421), "server_ip": fxServer2IP, "server_ipv6_net": fxServer2V6, "status": "ready",
	})
}

func TestAccMockVSwitchSavedRename(t *testing.T) {
	m := newMockRobot(t)
	const addr = "hetznerrobot_vswitch.parent"
	renamed := strings.Replace(vswitchWithSet, "shared", "renamed", 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: vswitchWithSet},
			{
				Config: renamed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					joinAfterVSwitchPlan{m},
				}},
				ExpectError: regexp.MustCompile("vSwitch membership changed since planning"),
			},
			// A fresh plan now includes the removal of 421.
			{
				PreConfig: func() {
					m.mu.Lock()
					defer m.mu.Unlock()
					rows := m.list("vswitch", nil)
					if len(rows) != 1 || rows[0]["name"] != "shared" || len(rows[0]["server"].([]map[string]any)) != 2 {
						t.Errorf("stale plan modified vSwitch: %+v", rows)
					}
				},
				Config: renamed,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "renamed"),
					resource.TestCheckResourceAttr(addr, "servers.#", "1"),
					resource.TestCheckTypeSetElemAttr(addr, "servers.*", "321"),
				),
			},
		},
	})
}

// A destructive one-step handover can detach the server between plan and
// Update. When Update runs it must reconcile against the current membership.
func TestAccMockVSwitchUpdateAfterDetach(t *testing.T) {
	newMockRobot(t)
	const addr = "hetznerrobot_vswitch.parent"
	renamed := strings.Replace(vswitchWithSet, "shared", "renamed", 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: vswitchWithMember},
			{Config: renamed, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "name", "renamed"),
				resource.TestCheckResourceAttr(addr, "servers.#", "1"),
				resource.TestCheckTypeSetElemAttr(addr, "servers.*", "321"),
				resource.TestCheckResourceAttr(addr, "server_details.0.status", "ready"),
			)},
			{Config: renamed, PlanOnly: true},
		},
	})
}

// Switch ownership in both directions without ever detaching a server.
func TestAccMockVSwitchMembershipMigration(t *testing.T) {
	m := newMockRobot(t)
	const parent = "hetznerrobot_vswitch.parent"
	const member = "hetznerrobot_vswitch_server.member"
	const forget = vswitchParent + `
removed {
  from = hetznerrobot_vswitch_server.member
  lifecycle {
    destroy = false
  }
}`
	attached := resource.TestCheckTypeSetElemAttr(parent, "servers.*", "321")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: vswitchWithSet, Check: attached},
			{Config: vswitchParent, Check: attached},
			{Config: vswitchWithMember, ResourceName: member, ImportState: true, ImportStatePersist: true,
				ImportStateIdFunc: func(s *terraformState) (string, error) {
					return s.RootModule().Resources[parent].Primary.Attributes["id"] + "/321", nil
				}},
			{Config: vswitchWithMember, Check: resource.TestCheckResourceAttr(member, "status", "ready")},
			{Config: forget, Check: resource.ComposeAggregateTestCheckFunc(attached, func(s *terraformState) error {
				if s.RootModule().Resources[member] != nil {
					return fmt.Errorf("membership still in state")
				}
				return nil
			})},
			{Config: vswitchWithSet, Check: attached},
			{Config: vswitchWithSet, PlanOnly: true},
		},
	})
	var writes []string
	for _, req := range m.requests {
		if strings.HasSuffix(req, "/server") {
			writes = append(writes, req)
		}
	}
	if len(writes) != 1 || !strings.HasPrefix(writes[0], "POST ") {
		t.Errorf("expected only the initial attachment, got %v", writes)
	}
}

// A rate limit on the read after an accepted join must not taint the
// membership and schedule a disruptive detach/reattach on the next apply.
func TestAccMockVSwitchJoinReadFailure(t *testing.T) {
	m := newMockRobot(t)
	m.put("vswitch", "4321", map[string]any{
		"id": int64(4321), "server": []map[string]any{}, "cancelled": false,
	})
	var joined, blocked atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && joined.Load() && !blocked.Swap(true) {
			status, body := mockErr(403, "RATE_LIMIT_EXCEEDED", "read limit")
			writeJSON(w, status, body)
			return
		}
		if r.Method == http.MethodPost {
			joined.Store(true)
		}
		m.ServeHTTP(w, r)
	}))
	defer api.Close()
	t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
	const config = `resource "hetznerrobot_vswitch_server" "web" {
  vswitch_id    = 4321
  server_number = 321
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config},
			{Config: config, Check: resource.TestCheckResourceAttr("hetznerrobot_vswitch_server.web", "status", "ready")},
			{Config: config, PlanOnly: true},
		},
	})
	if !blocked.Load() || m.count("POST ") != 1 || m.count("DELETE ") != 1 {
		t.Errorf("expected a single join and final teardown, got %v", m.requests)
	}
}
