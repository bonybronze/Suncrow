package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
)

// MaxCompanyLogoBytes bounds an uploaded company logo before it is persisted.
const MaxCompanyLogoBytes = 512 << 10

// CompanyLogoBlob is an uploaded logo stored with the company row.
type CompanyLogoBlob struct {
	ContentType string
	Data        []byte
}

// EnrichCompanyLogo fills the display URL and source without persisting the
// automatically discovered favicon. companies.logo remains the custom override.
func (s *CompanyStore) EnrichCompanyLogo(c *Company) error {
	if c == nil {
		return nil
	}
	uploaded, err := s.companyLogoUploaded(c.ID)
	if err != nil {
		return err
	}
	auto := ""
	if !uploaded && (c.Logo == nil || strings.TrimSpace(*c.Logo) == "") {
		if auto, err = s.AutoCompanyLogoURL(c.ID); err != nil {
			return err
		}
	}
	applyCompanyLogo(c, uploaded, auto)
	return nil
}

func applyCompanyLogo(c *Company, uploaded bool, auto string) {
	c.LogoURL = ""
	c.LogoSource = "default"
	c.AutoLogoURL = ""
	switch {
	case c.Logo != nil && strings.TrimSpace(*c.Logo) != "":
		c.LogoSource = "custom"
	case uploaded:
		c.LogoSource = "custom"
	case auto != "":
		c.AutoLogoURL = auto
		c.LogoSource = "auto"
	}
	if c.LogoSource != "default" {
		c.LogoURL = fmt.Sprintf("/api/companies/%d/logo?v=%s", c.ID, url.QueryEscape(c.UpdatedAt))
	}
}

// enrichCompanyLogosBatch resolves uploaded and automatic logo fallbacks for a
// company list with a fixed number of queries instead of per-company lookups.
func (s *CompanyStore) enrichCompanyLogosBatch(ctx context.Context, companies []*CompanyWithScope, ids []int64) error {
	uploaded := make(map[int64]bool, len(ids))
	uploadedRows, err := s.db.QueryContext(ctx, `
SELECT company_id FROM company_logos WHERE company_id = ANY($1::bigint[])`, ids)
	if err != nil {
		return err
	}
	for uploadedRows.Next() {
		var id int64
		if err := uploadedRows.Scan(&id); err != nil {
			_ = uploadedRows.Close()
			return err
		}
		uploaded[id] = true
	}
	if err := uploadedRows.Err(); err != nil {
		_ = uploadedRows.Close()
		return err
	}
	if err := uploadedRows.Close(); err != nil {
		return err
	}

	auto := make(map[int64]string, len(ids))
	assetRows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT ON (a.company_id)
       a.company_id,
       COALESCE(
           NULLIF(CASE WHEN a.favicon_url ~ '^https?://' THEN a.favicon_url END, ''),
           CASE WHEN a.url ~ '^https?://'
                THEN substring(a.url from '^(https?://[^/]+)') || '/favicon.ico'
           END) AS candidate
FROM assets a
WHERE a.company_id = ANY($1::bigint[])
  AND a.quality = 'ok'
  AND (a.favicon_url ~ '^https?://' OR a.url ~ '^https?://')
ORDER BY a.company_id,
         CASE WHEN a.type = 'root_domain' THEN 0 ELSE 1 END,
         CASE WHEN a.favicon_url ~ '^https?://' THEN 0 ELSE 1 END,
         a.id`, ids)
	if err != nil {
		return err
	}
	for assetRows.Next() {
		var id int64
		var candidate string
		if err := assetRows.Scan(&id, &candidate); err != nil {
			_ = assetRows.Close()
			return err
		}
		if candidate != "" {
			auto[id] = candidate
		}
	}
	if err := assetRows.Err(); err != nil {
		_ = assetRows.Close()
		return err
	}
	if err := assetRows.Close(); err != nil {
		return err
	}

	scopeRows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT ON (s.company_id)
       s.company_id,
       'https://' || regexp_replace(s.domain, '^\*\.', '') || '/favicon.ico'
FROM company_scope s
WHERE s.company_id = ANY($1::bigint[])
  AND s.approved_by_operator
  AND s.kind = 'domain'
  AND COALESCE(s.domain, '') <> ''
ORDER BY s.company_id, s.id`, ids)
	if err != nil {
		return err
	}
	for scopeRows.Next() {
		var id int64
		var candidate string
		if err := scopeRows.Scan(&id, &candidate); err != nil {
			_ = scopeRows.Close()
			return err
		}
		if auto[id] == "" && candidate != "" {
			auto[id] = candidate
		}
	}
	if err := scopeRows.Err(); err != nil {
		_ = scopeRows.Close()
		return err
	}
	if err := scopeRows.Close(); err != nil {
		return err
	}

	for _, cws := range companies {
		applyCompanyLogo(&cws.Company, uploaded[cws.ID], auto[cws.ID])
	}
	return nil
}

func (s *CompanyStore) companyLogoUploaded(companyID int64) (bool, error) {
	var uploaded bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM company_logos WHERE company_id = $1)`, companyID).Scan(&uploaded)
	return uploaded, err
}

// AutoCompanyLogoURL selects the most relevant favicon from the company's
// assets, then falls back to its primary domain scope rule.
func (s *CompanyStore) AutoCompanyLogoURL(companyID int64) (string, error) {
	var candidate string
	err := s.db.QueryRow(`
SELECT candidate
FROM (
    SELECT COALESCE(
               NULLIF(CASE WHEN a.favicon_url ~ '^https?://' THEN a.favicon_url END, ''),
               CASE WHEN a.url ~ '^https?://'
                    THEN substring(a.url from '^(https?://[^/]+)') || '/favicon.ico'
               END
           ) AS candidate,
           CASE WHEN a.type = 'root_domain' THEN 0 ELSE 1 END AS type_rank,
           CASE WHEN a.favicon_url ~ '^https?://' THEN 0 ELSE 1 END AS icon_rank,
           a.id
    FROM assets a
    WHERE a.company_id = $1
      AND a.quality = 'ok'
      AND (a.favicon_url ~ '^https?://' OR a.url ~ '^https?://')

    UNION ALL

    SELECT 'https://' || regexp_replace(s.domain, '^\*\.', '') || '/favicon.ico',
           2, 2, s.id
    FROM company_scope s
    WHERE s.company_id = $1
      AND s.approved_by_operator
      AND s.kind = 'domain'
      AND COALESCE(s.domain, '') <> ''
) candidates
WHERE COALESCE(candidate, '') <> ''
ORDER BY type_rank, icon_rank, id
LIMIT 1`, companyID).Scan(&candidate)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return candidate, err
}

// GetCompanyLogoBlob returns the uploaded logo, or nil when none exists.
func (s *CompanyStore) GetCompanyLogoBlob(companyID int64) (*CompanyLogoBlob, error) {
	blob := &CompanyLogoBlob{}
	err := s.db.QueryRow(`
SELECT content_type, bytes
FROM company_logos
WHERE company_id = $1`, companyID).Scan(&blob.ContentType, &blob.Data)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return blob, nil
}

// SetCompanyLogoURL stores a custom external image URL and clears an uploaded
// image so exactly one custom source is active.
func (s *CompanyStore) SetCompanyLogoURL(companyID int64, logo string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	res, err := tx.Exec(`UPDATE companies SET logo = $2, updated_at = now() WHERE id = $1`, companyID, logo)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrCompanyNotFound
	}
	if _, err := tx.Exec(`DELETE FROM company_logos WHERE company_id = $1`, companyID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetCompanyLogoBlob stores an uploaded image as the custom logo.
func (s *CompanyStore) SetCompanyLogoBlob(companyID int64, contentType string, data []byte) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	res, err := tx.Exec(`UPDATE companies SET logo = NULL, updated_at = now() WHERE id = $1`, companyID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrCompanyNotFound
	}
	if _, err := tx.Exec(`
INSERT INTO company_logos(company_id, content_type, bytes, updated_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (company_id) DO UPDATE SET
    content_type = EXCLUDED.content_type,
    bytes = EXCLUDED.bytes,
    updated_at = now()`, companyID, contentType, data); err != nil {
		return err
	}
	return tx.Commit()
}

// ResetCompanyLogo removes custom overrides and returns to automatic discovery.
func (s *CompanyStore) ResetCompanyLogo(companyID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	res, err := tx.Exec(`UPDATE companies SET logo = NULL, updated_at = now() WHERE id = $1`, companyID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrCompanyNotFound
	}
	if _, err := tx.Exec(`DELETE FROM company_logos WHERE company_id = $1`, companyID); err != nil {
		return err
	}
	return tx.Commit()
}
