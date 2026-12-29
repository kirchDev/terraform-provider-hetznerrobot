# Use an existing transaction ID from the last 30 days.
data "hetznerrobot_server_order" "current" {
  transaction_id = "B20261012-1234567-251479"
}

output "server_number" {
  value = data.hetznerrobot_server_order.current.server_number
}
