package provider

import (
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestServerCancellationReservation(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"reserved":true}`, true},
		{`{"reservation":true}`, true},
		{`{"reserved":false,"reservation":true}`, false},
		{`{"reserved":null,"reservation":true}`, true},
		{`{}`, false},
	} {
		var got apiCancellation
		if err := json.Unmarshal([]byte(tc.body), &got); err != nil {
			t.Fatal(err)
		}
		var model serverCancellationModel
		model.fill(got)
		if model.Reserved != types.BoolValue(tc.want) || model.ReserveLocation.ValueBool() != tc.want {
			t.Errorf("%s imported as reserved=%s, reserve_location=%s", tc.body, model.Reserved, model.ReserveLocation)
		}
	}
}
