# Use an existing transaction ID from the last 30 days.
data "hetznerrobot_server_addon_order" "current" {
  transaction_id = "B20261012-1234569-S33055"
}

output "resources" {
  value = data.hetznerrobot_server_addon_order.current.resources
}
