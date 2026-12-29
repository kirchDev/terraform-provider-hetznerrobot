# Use an existing transaction ID from the last 30 days.
data "hetznerrobot_server_market_order" "current" {
  transaction_id = "B20261012-1234568-251479"
}

output "datacenter" {
  value = data.hetznerrobot_server_market_order.current.datacenter
}
