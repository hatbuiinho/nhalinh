package memorial

import (
	"context"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestUrnReturnImportPreview(t *testing.T) {
	ctx := context.Background()
	service := NewService(NewMemoryStore(), time.Now)
	actor := Actor{ID: "admin", Role: "admin"}
	house, err := service.CreateHouse(ctx, actor, HouseInput{Name: "Phật Quang"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ImportSpirits(ctx, actor, house.ID, mustSpiritImportWorkbook(t,
		[]string{"Nguyễn Văn An", "", "1950", "", "", "", "", "", "", "", "", ""},
		[]string{"Nguyễn Văn An", "", "1951", "", "", "", "", "", "", "", "", ""},
	))
	if err != nil {
		t.Fatal(err)
	}
	file := excelize.NewFile()
	defer file.Close()
	rows := [][]string{
		urnReturnHeaders,
		{"Nguyễn Văn An", "1950", "", "", "2024-06-01"},
		{"Nguyễn Văn An"},
		{"Nguyễn Văn An", "1951", "", "", "2024-02-30"},
		{"Nguyễn Văn An", "1950"},
	}
	for i, row := range rows {
		cell, err := excelize.CoordinatesToCellName(1, i+1)
		if err != nil {
			t.Fatal(err)
		}
		if err = file.SetSheetRow("Sheet1", cell, &row); err != nil {
			t.Fatal(err)
		}
	}
	buf, err := file.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	preview, count, err := service.ImportUrnReturns(ctx, actor, house.ID, buf.Bytes(), true)
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 || preview.Matched != 1 || len(preview.Errors) != 3 || len(preview.Matches) != 1 || preview.Matches[0].Row != 2 {
		t.Fatalf("unexpected import result: count=%d preview=%#v", count, preview)
	}
	for i, issue := range preview.Errors {
		if issue.RowNumber != i+3 {
			t.Fatalf("unexpected error row: %#v", issue)
		}
	}
}
