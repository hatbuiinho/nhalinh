package memorial

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/xuri/excelize/v2"
)

var urnReturnHeaders = []string{"Họ tên", "Năm sinh", "Năm mất", "Vị trí", "Ngày hoàn trả", "Người nhận", "Quan hệ", "Ghi chú bàn giao"}

type UrnReturnMatch struct {
	Row      int    `json:"row"`
	Name     string `json:"name"`
	Position string `json:"position"`
}
type UrnReturnPreview struct {
	Matches []UrnReturnMatch    `json:"matches"`
	Matched int                 `json:"matched"`
	Errors  []SpiritImportIssue `json:"errors"`
}

type urnReturnRow struct {
	spiritID, date, recipient, relationship, notes string
}

type urnReturnImporter interface {
	importUrnReturns(context.Context, string, []urnReturnRow, time.Time) (int, error)
}

func (s *Service) ImportUrnReturns(ctx context.Context, actor Actor, houseID string, raw []byte, commit bool) (UrnReturnPreview, int, error) {
	preview := UrnReturnPreview{Errors: []SpiritImportIssue{}, Matches: []UrnReturnMatch{}}
	if err := s.requireWrite(ctx, actor, houseID); err != nil {
		return preview, 0, err
	}
	file, err := excelize.OpenReader(bytes.NewReader(raw), excelize.Options{UnzipSizeLimit: 32 << 20, UnzipXMLSizeLimit: 16 << 20})
	if err != nil {
		return preview, 0, fmt.Errorf("%w: file Excel không hợp lệ", ErrInvalidInput)
	}
	defer file.Close()
	sheets := file.GetSheetList()
	if len(sheets) == 0 {
		return preview, 0, fmt.Errorf("%w: thiếu sheet dữ liệu", ErrInvalidInput)
	}
	rows, err := file.GetRows(sheets[0])
	if err != nil || len(rows) < 2 || len(rows) > maxSpiritImportRows+1 {
		return preview, 0, fmt.Errorf("%w: file cần có từ 1 đến 5000 dòng dữ liệu", ErrInvalidInput)
	}
	columns := map[string]int{}
	for i, v := range rows[0] {
		columns[fold(v)] = i
	}
	for _, header := range urnReturnHeaders {
		if _, ok := columns[fold(header)]; !ok {
			return preview, 0, fmt.Errorf("%w: thiếu cột %q", ErrInvalidInput, header)
		}
	}
	spirits := map[string][]Spirit{}
	for offset := 0; ; {
		page, total, err := s.store.ListSpirits(ctx, actor, SearchOptions{HouseID: houseID, Limit: 500, Offset: offset})
		if err != nil {
			return preview, 0, err
		}
		for _, spirit := range page {
			spirits[fold(spirit.FullName)] = append(spirits[fold(spirit.FullName)], spirit)
		}
		offset += len(page)
		if len(page) == 0 || offset >= total {
			break
		}
	}
	seen := map[string]bool{}
	plan := make([]urnReturnRow, 0, len(rows)-1)
	for index, row := range rows[1:] {
		if strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		addError := func(message string) {
			preview.Errors = append(preview.Errors, SpiritImportIssue{RowNumber: index + 2, Message: message})
		}
		get := func(i int) string {
			at := columns[fold(urnReturnHeaders[i])]
			if at >= len(row) {
				return ""
			}
			return strings.TrimSpace(row[at])
		}
		name, birth, death, position, date := get(0), get(1), get(2), get(3), get(4)
		if name == "" {
			addError("Thiếu họ tên")
			continue
		}
		if date != "" {
			if _, err := time.Parse(time.DateOnly, date); err != nil || len(date) != 10 || strings.HasPrefix(date, "0000") {
				addError("Ngày hoàn trả phải theo định dạng YYYY-MM-DD")
				continue
			}
		}
		var matches []Spirit
		for _, spirit := range spirits[fold(name)] {
			if (birth == "" || birth == spirit.BirthYear) && (death == "" || death == spirit.DeathYear) && (position == "" || strings.EqualFold(position, spirit.PositionName)) {
				matches = append(matches, spirit)
			}
		}
		if len(matches) != 1 {
			addError("Cần khớp đúng một Hương linh trong Nhà Linh đã chọn")
			continue
		}
		id := matches[0].ID
		if seen[id] {
			addError("Hương linh bị lặp trong file")
			continue
		}
		recipient, relationship, notes := get(5), get(6), get(7)
		if len([]rune(recipient)) > 200 || len([]rune(relationship)) > 200 || len([]rune(notes)) > 1000 {
			addError("Thông tin người nhận hoặc ghi chú vượt quá độ dài cho phép")
			continue
		}
		seen[id] = true
		preview.Matches = append(preview.Matches, UrnReturnMatch{Row: index + 2, Name: matches[0].FullName, Position: matches[0].PositionName})
		plan = append(plan, urnReturnRow{spiritID: id, date: date, recipient: recipient, relationship: relationship, notes: notes})
	}
	preview.Matched = len(plan)
	if !commit || len(preview.Errors) > 0 {
		return preview, 0, nil
	}
	if len(plan) == 0 {
		return preview, 0, fmt.Errorf("%w: file không có dữ liệu", ErrInvalidInput)
	}
	store, ok := s.store.(urnReturnImporter)
	if !ok {
		return preview, 0, fmt.Errorf("urn return import storage unavailable")
	}
	count, err := store.importUrnReturns(ctx, houseID, plan, s.now().UTC())
	return preview, count, err
}

func (s *PostgresStore) importUrnReturns(ctx context.Context, houseID string, rows []urnReturnRow, now time.Time) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	// Every batch acquires the same house lock before writing.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), 71)`, houseID); err != nil {
		return 0, err
	}
	count := 0
	for _, row := range rows {
		var spiritID string
		err = tx.QueryRow(ctx, `SELECT id FROM spirits WHERE id=$1 AND house_id=$2 AND deleted_at IS NULL FOR UPDATE`, row.spiritID, houseID).Scan(&spiritID)
		if err == pgx.ErrNoRows {
			return 0, fmt.Errorf("%w: Hương linh đã thay đổi Nhà Linh hoặc bị xóa", ErrInvalidInput)
		}
		if err != nil {
			return 0, err
		}
		var urnID, location string
		err = tx.QueryRow(ctx, `INSERT INTO urns(id,spirit_id,status,created_at,updated_at)
    VALUES($1,$2,'returned',$3,$3)
    ON CONFLICT (spirit_id) DO UPDATE SET status='returned',updated_at=$3 WHERE urns.status<>'returned'
    RETURNING id,storage_location`, newID("urn"), spiritID, now).Scan(&urnID, &location)
		statusChanged := err == nil
		if err == pgx.ErrNoRows {
			err = tx.QueryRow(ctx, `SELECT id,storage_location FROM urns WHERE spirit_id=$1`, spiritID).Scan(&urnID, &location)
		}
		if err != nil {
			return 0, err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO urn_returns(urn_id,returned_at,recipient,relationship,notes,updated_at)
   VALUES($1,NULLIF($2,'')::date,$3,$4,$5,$6)
   ON CONFLICT(urn_id) DO UPDATE SET returned_at=COALESCE(EXCLUDED.returned_at,urn_returns.returned_at),
    recipient=COALESCE(NULLIF(EXCLUDED.recipient,''),urn_returns.recipient),
    relationship=COALESCE(NULLIF(EXCLUDED.relationship,''),urn_returns.relationship),
    notes=COALESCE(NULLIF(EXCLUDED.notes,''),urn_returns.notes),updated_at=EXCLUDED.updated_at
   WHERE (urn_returns.returned_at,urn_returns.recipient,urn_returns.relationship,urn_returns.notes) IS DISTINCT FROM
    (COALESCE(EXCLUDED.returned_at,urn_returns.returned_at),COALESCE(NULLIF(EXCLUDED.recipient,''),urn_returns.recipient),
     COALESCE(NULLIF(EXCLUDED.relationship,''),urn_returns.relationship),COALESCE(NULLIF(EXCLUDED.notes,''),urn_returns.notes))`,
			urnID, row.date, row.recipient, row.relationship, row.notes, now)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec(ctx, `UPDATE spirits SET has_urn=false,updated_at=$2 WHERE id=$1 AND has_urn`, spiritID, now); err != nil {
			return 0, err
		}
		if statusChanged || tag.RowsAffected() > 0 {
			if _, err = tx.Exec(ctx, `INSERT INTO urn_history(id,urn_id,status,storage_location,changed_at,notes,created_at)
    SELECT $1,$2,'returned',$3,COALESCE(returned_at,NULLIF($4,'')::date),'Nhập hồ sơ hoàn trả từ Excel',$5 FROM urn_returns WHERE urn_id=$2`,
				newID("urn-history"), urnID, location, now.Format(time.DateOnly), now); err != nil {
				return 0, err
			}
			count++
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return count, nil
}

type UrnReturnDetails struct {
	Date         string `json:"date"`
	Recipient    string `json:"recipient"`
	Relationship string `json:"relationship"`
	Notes        string `json:"notes"`
}

type urnReturnReader interface {
	getUrnReturn(context.Context, string) (*UrnReturnDetails, error)
}

func (s *Service) GetUrnReturn(ctx context.Context, actor Actor, id string) (*UrnReturnDetails, error) {
	urn, err := s.store.GetUrn(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if err = s.requireWrite(ctx, actor, urn.HouseID); err != nil {
		return nil, err
	}
	store, ok := s.store.(urnReturnReader)
	if !ok {
		return nil, nil
	}
	return store.getUrnReturn(ctx, id)
}

func (s *PostgresStore) getUrnReturn(ctx context.Context, id string) (*UrnReturnDetails, error) {
	var v UrnReturnDetails
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(returned_at::text,''),recipient,relationship,notes FROM urn_returns WHERE urn_id=$1`, id).Scan(&v.Date, &v.Recipient, &v.Relationship, &v.Notes)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &v, err
}
