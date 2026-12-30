# Omit servers here so other memberships are left alone.
resource "hetznerrobot_vswitch" "shared" {
  name = "shared"
  vlan = 4000
}

resource "hetznerrobot_vswitch_server" "web" {
  vswitch_id    = hetznerrobot_vswitch.shared.id
  server_number = 321
}
