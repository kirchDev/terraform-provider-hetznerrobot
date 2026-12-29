data "hetznerrobot_ip_mac" "additional" {
  ip = "192.0.2.10"
}

output "separate_mac" {
  value = data.hetznerrobot_ip_mac.additional.mac
}

output "supports_separate_mac" {
  value = data.hetznerrobot_ip_mac.additional.available
}
