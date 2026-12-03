# Deprecated: Hetzner removes traffic warnings on 2027-01-12 — read the subnet
# with the hetznerrobot_subnet data source instead.
resource "hetznerrobot_subnet" "v6" {
  ip               = "2a01:4f8:111:4221::"
  traffic_warnings = true
  traffic_monthly  = 20 # GB
}
