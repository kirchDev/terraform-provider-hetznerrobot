# Adopts an IP to manage its traffic warnings; destroying it only forgets it.
# Deprecated: Hetzner removes traffic warnings on 2027-01-12 — read the IP with
# the hetznerrobot_ip data source instead.
resource "hetznerrobot_ip" "main" {
  ip               = "123.123.123.123"
  traffic_warnings = true
  traffic_hourly   = 500  # MB
  traffic_daily    = 5000 # MB
  traffic_monthly  = 50   # GB
}
