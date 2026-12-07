package quota_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/quota"
)

func BenchmarkAccountsPanelState(b *testing.B) {
	transport := &recorder{reply: func(c call) (int, string) {
		return 200, `{"data":{"quota":{"limit":500000,"used":125000,"resetAt":1767225600}},"balance_infos":[{"currency":"CNY","total_balance":"12.00"}],"is_available":true}`
	}}
	a := quota.New(quota.Options{Credentials: func(string) string { return "test-key" }, HTTPClient: transport.client()})
	connections := make([]quota.ConnectionView, 10)
	for i := range connections {
		connections[i] = quota.ConnectionView{ID: fmt.Sprintf("conn-%d", i), Name: fmt.Sprintf("Connection %d", i), HasCredential: i%2 == 0}
	}
	for i := 0; i < 20; i++ {
		row := map[string]any{"adapter": "deepseek", "sourceId": fmt.Sprintf("source-%d", i), "credentialRef": "connection:" + connections[i%len(connections)].ID}
		if i%2 != 0 {
			row["adapter"], row["kind"], row["unit"] = "custom", "coding_plan", "tokens"
			row["endpoint"], row["windowLabel"] = "https://relay.example.test/api/quota", "5h"
			row["fields"] = map[string]any{"limit": "data.quota.limit", "used": "data.quota.used", "resetAt": "data.quota.resetAt"}
		}
		if _, err := a.AddSource(row); err != nil {
			b.Fatal(err)
		}
	}
	a.Refresh(context.Background(), nil, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = a.PanelState(connections)
	}
}
