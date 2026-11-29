package reports

import (
	"context"
	"testing"

	dq "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/domain/qianchuan"
	dr "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/domain/reports"
	port "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/ports/reports"
)

type breakdownSchemaReader struct{ qianchuanUnifiedReaderStub }

func (r *breakdownSchemaReader) FetchSchemas(_ context.Context, request port.SchemaRequest) ([]dr.QianchuanSchema, error) {
	return []dr.QianchuanSchema{{Topic: request.Topics[0], Dimensions: []string{"product_id", "stat_time_day"}, Metrics: []string{"stat_cost"}}}, nil
}

func TestQianchuanCustomRejectsDuplicateDimensionsAcrossPages(t *testing.T) {
	for _, tc := range []struct {
		name, secondDay string
		duplicate       bool
	}{{"same identity with changed metrics", "2026-11-28", true}, {"same product on different day", "2026-11-29", false}} {
		t.Run(tc.name, func(t *testing.T) {
			row := func(day string, cost int) dr.QianchuanReportRow {
				return dr.QianchuanReportRow{Dimensions: map[string]any{"product_id": "3001", "stat_time_day": day}, Metrics: map[string]any{"stat_cost": cost}}
			}
			reader := &breakdownSchemaReader{qianchuanUnifiedReaderStub{dataPages: map[int]dr.QianchuanReportPage{
				1: {Rows: []dr.QianchuanReportRow{row("2026-11-28", 30)}, PageInfo: dq.PageInfo{Page: 1, TotalPages: 2, TotalNumber: 2}},
				2: {Rows: []dr.QianchuanReportRow{row(tc.secondDay, 31)}, PageInfo: dq.PageInfo{Page: 2, TotalPages: 2, TotalNumber: 2}},
			}}}
			result, err := (Service{Tokens: &qianchuanReportTokenStub{}, UnifiedReader: reader}).QianchuanCustom(context.Background(), QianchuanCustomQuery{CredentialScope: CredentialScope{AdvertiserID: "1001"}, StartDate: "2026-11-28", EndDate: "2026-11-29", DataTopic: QianchuanOverallProductTopic, Dimensions: []string{"product_id", "stat_time_day"}, Metrics: []string{"stat_cost"}})
			if tc.duplicate {
				if err == nil || len(result.Rows) != 0 {
					t.Fatalf("duplicate reported as complete: %+v %v", result, err)
				}
				return
			}
			if err != nil || len(result.Rows) != 2 || result.Truncated {
				t.Fatalf("valid breakdown lost: %+v %v", result, err)
			}
		})
	}
}

func TestMarketingExtraMaterialsIncludeHistoricalRowsAndEmptyInventory(t *testing.T) {
	for _, inventory := range []bool{true, false} {
		for _, extra := range []bool{true, false} {
			promotion := dr.MarketingPromotion{PromotionID: "1001", ProjectID: "4001"}
			if inventory {
				promotion.Materials = []dr.MarketingVideoMaterial{{MaterialID: "2001", VideoID: "v1"}}
			}
			row := func(id, cost string) dr.MarketingReportRow {
				return dr.MarketingReportRow{Dimensions: map[string]string{"material_id": id, "cdp_promotion_id": "1001"}, Metrics: map[string]string{"stat_cost": cost}}
			}
			rows := []dr.MarketingReportRow{row("2001", "10"), row("2002", "20")}
			reader := &marketingReportReaderStub{promotionPages: map[int]dr.MarketingPromotionPage{1: {Rows: []dr.MarketingPromotion{promotion}, Page: 1, PageSize: 20, TotalPages: 1, TotalNumber: 1}}, reportPages: map[int]dr.MarketingReportPage{1: {Rows: rows, TotalMetrics: map[string]string{"stat_cost": "30"}, Page: 1, PageSize: 100, TotalPages: 1, TotalNumber: 2}}}
			result, err := (MarketingService{Tokens: &marketingReportTokenStub{}, Reader: reader}).Materials(context.Background(), MarketingMaterialQuery{CredentialScope: CredentialScope{AdvertiserID: "3001"}, StartDate: "2026-11-29", EndDate: "2026-11-29", IncludeExtraReportMaterials: extra, Metrics: []string{"stat_cost"}})
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if inventory {
				want = 1
			}
			if extra {
				want = 2
			}
			if len(result.Rows) != want {
				t.Fatalf("inventory=%v extra=%v: %+v", inventory, extra, result.Rows)
			}
			if extra {
				if len(reader.reportRequests) != 1 || len(reader.reportRequests[0].Filters) != 1 || reader.reportRequests[0].Filters[0].Values[0] != "1001" {
					t.Fatal("historical report lost exact promotion scope")
				}
				if result.Rows[1]["material_id"] != "2002" || result.Rows[1]["stat_cost"] != "20" || result.Rows[1]["video_id"] != nil || result.Rows[1]["inventory_status"] != "not_in_current_inventory" {
					t.Fatalf("historical metrics or metadata incorrect: %+v", result.Rows)
				}
			}
		}
	}
}

func TestMarketingExtraScopeCannotInferPromotionFromInventoryAlone(t *testing.T) {
	materials := []map[string]any{{"material_id": "2001", "promotion_id": "1001"}}
	reports := []dr.MarketingReportRow{{Dimensions: map[string]string{"material_id": "2001"}, Metrics: map[string]string{"stat_cost": "30"}}}
	promotions := []dr.MarketingPromotion{{PromotionID: "1001"}, {PromotionID: "1002"}}
	rows := joinMarketingMaterialRows(materials, reports, promotions)
	if len(rows) != 1 || rows[0]["has_report_data"] != false || rows[0]["stat_cost"] != nil {
		t.Fatalf("broader report scope attributed by inventory alone: %+v", rows)
	}
}
