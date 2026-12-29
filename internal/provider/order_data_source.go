package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kirchDev/terraform-provider-hetznerrobot/internal/client"
)

// Lookups decode the full GET response independently of the small response
// required to save a paid order. A product can disappear from the catalogue
// while its order is still readable.
type apiOrderDetails struct {
	apiTransactionHeader
	ServerIP      client.FlexString   `json:"server_ip"`
	Comment       client.FlexString   `json:"comment"`
	AuthorizedKey []apiTransactionKey `json:"authorized_key"`
	HostKey       []apiTransactionKey `json:"host_key"`
	Addons        client.StringOrList `json:"addons"`
	Product       struct {
		ID           client.FlexString   `json:"id"`
		Name         client.FlexString   `json:"name"`
		Description  client.StringOrList `json:"description"`
		Traffic      client.FlexString   `json:"traffic"`
		Dist         client.FlexString   `json:"dist"`
		Lang         client.FlexString   `json:"lang"`
		Location     client.FlexString   `json:"location"`
		CPU          client.FlexString   `json:"cpu"`
		CPUBenchmark client.FlexInt      `json:"cpu_benchmark"`
		MemorySize   client.FlexInt      `json:"memory_size"`
		HDDSize      client.FlexInt      `json:"hdd_size"`
		HDDText      client.FlexString   `json:"hdd_text"`
		HDDCount     client.FlexInt      `json:"hdd_count"`
		Datacenter   client.FlexString   `json:"datacenter"`
		NetworkSpeed client.FlexString   `json:"network_speed"`
	} `json:"product"`
}

type apiAddonOrderDetails struct {
	apiTransactionHeader
	Product struct {
		ID    client.FlexString `json:"id"`
		Name  client.FlexString `json:"name"`
		Type  client.FlexString `json:"type"`
		Price *apiOrderPrice    `json:"price"`
	} `json:"product"`
	Resources []apiAddonResource `json:"resources"`
}

type apiTransactionKey struct {
	Key struct {
		Name        client.FlexString `json:"name"`
		Fingerprint client.FlexString `json:"fingerprint"`
		Type        client.FlexString `json:"type"`
		Size        client.FlexInt    `json:"size"`
	} `json:"key"`
}

type orderKeyModel struct {
	Name        types.String `tfsdk:"name"`
	Fingerprint types.String `tfsdk:"fingerprint"`
	Type        types.String `tfsdk:"type"`
	Size        types.Int64  `tfsdk:"size"`
}

func orderKeys(keys []apiTransactionKey) []orderKeyModel {
	out := make([]orderKeyModel, len(keys))
	for i, k := range keys {
		out[i] = orderKeyModel{Name: flexStr(k.Key.Name), Fingerprint: flexStr(k.Key.Fingerprint),
			Type: flexStr(k.Key.Type), Size: flexInt(k.Key.Size)}
	}
	return out
}

type transactionModel struct {
	TransactionID types.String `tfsdk:"transaction_id"`
	Date          types.String `tfsdk:"date"`
	Status        types.String `tfsdk:"status"`
	ServerNumber  types.Int64  `tfsdk:"server_number"`
	ProductName   types.String `tfsdk:"product_name"`
}

func (h apiTransactionHeader) model(name client.FlexString) transactionModel {
	return transactionModel{TransactionID: types.StringValue(h.ID), Date: flexStr(h.Date), Status: types.StringValue(h.Status),
		ServerNumber: flexInt(h.ServerNumber), ProductName: flexStr(name)}
}

type serverTransactionModel struct {
	transactionModel
	ServerIP       types.String    `tfsdk:"server_ip"`
	Comment        types.String    `tfsdk:"comment"`
	AuthorizedKeys []orderKeyModel `tfsdk:"authorized_keys"`
	HostKeys       []orderKeyModel `tfsdk:"host_keys"`
	Addons         types.List      `tfsdk:"addons"`
	Description    types.List      `tfsdk:"description"`
	Traffic        types.String    `tfsdk:"traffic"`
	Dist           types.String    `tfsdk:"dist"`
	Lang           types.String    `tfsdk:"lang"`
}

type serverOrderDSModel struct {
	serverTransactionModel
	ProductID types.String `tfsdk:"product_id"`
	Location  types.String `tfsdk:"location"`
}

type marketOrderDSModel struct {
	serverTransactionModel
	ProductID    types.Int64  `tfsdk:"product_id"`
	CPU          types.String `tfsdk:"cpu"`
	CPUBenchmark types.Int64  `tfsdk:"cpu_benchmark"`
	MemorySize   types.Int64  `tfsdk:"memory_size"`
	HDDSize      types.Int64  `tfsdk:"hdd_size"`
	HDDText      types.String `tfsdk:"hdd_text"`
	HDDCount     types.Int64  `tfsdk:"hdd_count"`
	Datacenter   types.String `tfsdk:"datacenter"`
	NetworkSpeed types.String `tfsdk:"network_speed"`
}

type addonOrderDSModel struct {
	transactionModel
	ProductID   types.String              `tfsdk:"product_id"`
	ProductType types.String              `tfsdk:"product_type"`
	Price       *orderPriceModel          `tfsdk:"price"`
	Resources   []addonOrderResourceModel `tfsdk:"resources"`
}

type orderDataSource struct {
	dataSourceBase
	kind string
}

// NewServerOrderDataSource reads one standard server order.
func NewServerOrderDataSource() datasource.DataSource { return &orderDataSource{kind: "server"} }

// NewServerMarketOrderDataSource reads one server market order.
func NewServerMarketOrderDataSource() datasource.DataSource {
	return &orderDataSource{kind: "server_market"}
}

// NewServerAddonOrderDataSource reads one server addon order.
func NewServerAddonOrderDataSource() datasource.DataSource {
	return &orderDataSource{kind: "server_addon"}
}

func (d *orderDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.kind + "_order"
}

func orderKeyAttrs() map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"name":        dsStr("Key name, if reported."),
		"fingerprint": dsStr("SSH key fingerprint."),
		"type":        dsStr("Key algorithm."),
		"size":        dsInt("Key size in bits."),
	}
}

func (d *orderDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]dschema.Attribute{
		"transaction_id": dsRequiredStr("ID of a single Robot order transaction."),
		"date":           dsStr("Date the order was placed."),
		"status":         dsStr("Transaction status (`in process`, `ready` or `cancelled`)."),
		"server_number":  dsInt("Server number, if assigned."),
		"product_id":     dsStr("ID of the ordered product."),
		"product_name":   dsStr("Name of the ordered product."),
	}
	label := "standard server"
	if d.kind == "server_addon" {
		label = "server addon"
		attrs["product_type"] = dsStr("Addon type, or `null` when the transaction omits it.")
		attrs["price"] = dsObject("Addon price at the time of the order, if reported.", orderPriceDSAttrs())
		attrs["resources"] = dsList("Resources delivered by the order.", map[string]dschema.Attribute{
			"type": dsStr("Resource type, e.g. `ip` or `subnet`."),
			"id":   dsStr("IP address or subnet network address."),
		})
	} else {
		attrs["server_ip"] = dsStr("Main IPv4 address, if assigned.")
		attrs["comment"] = dsStr("Order comment, if supplied.")
		attrs["authorized_keys"] = dsList("SSH keys authorized by the order.", orderKeyAttrs())
		attrs["host_keys"] = dsList("SSH host keys reported by the transaction.", orderKeyAttrs())
		attrs["addons"] = dsStrList("IDs of the ordered addons.")
		attrs["description"] = dsStrList("Product description lines recorded on the transaction.")
		attrs["traffic"] = dsStr("Included traffic.")
		attrs["dist"] = dsStr("Selected distribution.")
		attrs["lang"] = dsStr("Selected installation language.")
		if d.kind == "server_market" {
			label = "server market"
			attrs["product_id"] = dsInt("ID of the ordered market offer.")
			product := marketProductDSAttrs()
			for _, k := range []string{"cpu", "cpu_benchmark", "memory_size", "hdd_size", "hdd_text", "hdd_count", "datacenter", "network_speed"} {
				attrs[k] = product[k]
			}
		} else {
			attrs["location"] = dsStr("Selected server location.")
		}
	}
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Reads one existing " + label + " order by transaction ID. This is a read-only lookup. " +
			"It never places an order or waits for completion. Robot requires ordering access and keeps transactions for 30 days. " +
			"An expired or unknown ID returns an error. For long-lived configuration, use the delivered resource's identifier instead.",
		Attributes: attrs,
	}
}

func (d *orderDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("transaction_id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key := id.ValueString()
	if d.kind == "server_addon" {
		tx, err := readTransaction[apiAddonOrderDetails](ctx, d.client, addonTransactionPath(key), key)
		if err != nil {
			resp.Diagnostics.AddError("Error reading order transaction", err.Error())
			return
		}
		p := tx.Product
		model := addonOrderDSModel{transactionModel: tx.model(p.Name), ProductID: flexStr(p.ID), ProductType: flexStr(p.Type),
			Resources: addonOrderResources(tx.Resources)}
		if p.Price != nil {
			price := orderPrice(*p.Price)
			model.Price = &price
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
		return
	}
	tx, err := readTransaction[apiOrderDetails](ctx, d.client, "/order/"+d.kind+"/transaction/"+escape(key), key)
	if err != nil {
		resp.Diagnostics.AddError("Error reading order transaction", err.Error())
		return
	}
	p := tx.Product
	server := serverTransactionModel{transactionModel: tx.model(p.Name), ServerIP: flexStr(tx.ServerIP), Comment: flexStr(tx.Comment),
		AuthorizedKeys: orderKeys(tx.AuthorizedKey), HostKeys: orderKeys(tx.HostKey), Addons: stringList(tx.Addons.Values()),
		Description: stringList(p.Description.Values()), Traffic: flexStr(p.Traffic), Dist: flexStr(p.Dist), Lang: flexStr(p.Lang)}
	if d.kind == "server_market" {
		n, err := parseInt64(p.ID.Value, "market product id")
		if err != nil {
			resp.Diagnostics.AddError("Error reading order transaction", err.Error())
			return
		}
		model := marketOrderDSModel{serverTransactionModel: server, ProductID: types.Int64Value(n), CPU: flexStr(p.CPU),
			CPUBenchmark: flexInt(p.CPUBenchmark), MemorySize: flexInt(p.MemorySize), HDDSize: flexInt(p.HDDSize),
			HDDText: flexStr(p.HDDText), HDDCount: flexInt(p.HDDCount), Datacenter: flexStr(p.Datacenter), NetworkSpeed: flexStr(p.NetworkSpeed)}
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
		return
	}
	model := serverOrderDSModel{serverTransactionModel: server, ProductID: flexStr(p.ID), Location: flexStr(p.Location)}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
