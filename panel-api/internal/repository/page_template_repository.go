package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"gorm.io/gorm"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/branding"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

// PageTemplateRepository wraps the page_templates table. Rows are
// addressed by key; the canonical set lives in
// models.AllPageTemplateKeys. Admin API validates incoming key
// against that set.
type PageTemplateRepository interface {
	List(ctx context.Context) ([]models.PageTemplate, error)
	Get(ctx context.Context, key string) (*models.PageTemplate, error)
	Upsert(ctx context.Context, key, content string) error
	EnsureDefaults(ctx context.Context) (seeded int, err error)
}

type pageTemplateRepo struct{ db *gorm.DB }

func NewPageTemplateRepository(db *gorm.DB) PageTemplateRepository {
	return &pageTemplateRepo{db: db}
}

func (r *pageTemplateRepo) List(ctx context.Context) ([]models.PageTemplate, error) {
	var rows []models.PageTemplate
	if err := r.db.WithContext(ctx).Order("`key` ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *pageTemplateRepo) Get(ctx context.Context, key string) (*models.PageTemplate, error) {
	var row models.PageTemplate
	if err := r.db.WithContext(ctx).Where("`key` = ?", key).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &row, nil
}

func (r *pageTemplateRepo) Upsert(ctx context.Context, key, content string) error {
	now := time.Now().UTC()
	row := models.PageTemplate{Key: key, Content: content, UpdatedAt: now}

	// Try update first; if zero rows affected, insert.
	res := r.db.WithContext(ctx).
		Model(&models.PageTemplate{}).
		Where("`key` = ?", key).
		Updates(map[string]any{"content": content, "updated_at": now})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		return nil
	}
	return r.db.WithContext(ctx).Create(&row).Error
}

// retiredDefaultBodies holds the SHA-256 of built-in bodies that are no
// longer the default, per key. A stored row still byte-equal to one was
// never edited by the admin, so EnsureDefaults moves it to the current
// default. GH #2422: the three earlier domain default pages showed the
// account's login and document root, and that page is now public on every
// site without an index file.
var retiredDefaultBodies = map[string]map[string]bool{
	models.PageTemplateDomainDefaultIndex: {
		"7cda477b809902b9a61ec463a5e0199703d4d6a521dca0e4084de2a50c73fdee": true, // previous shipped default
		"af99a18de20dbad74d06e7dd4211e9105a19401b13e565fb1078d269dab2b74d": true, // M28, 2026-04
		"82f594b0c579d7b15e0a8006c6c47f0455fa637425d4dcc1478fd6ff49f5e7f7": true, // branded, 2026-06
		"cdaf2b7f88e355d7ebc07d1efaf7df31ccdee208746472f10e4b2ae52823445d": true, // bare logo, 2026-06
	},
	models.PageTemplateError403: {
		"77d41037688463d040cd52ec95372900bb1dfe509a000ec2be92b56fa5dd1f55": true,
	},
	models.PageTemplateError404: {
		"9dd81997836bd617ca7f98c9d0260015d5f0d9a57fe2a5a8b504514b052e00df": true,
	},
	models.PageTemplateError500: {
		"9d962e03b67e532af04fd5a7a86381df325c5d264853cbcd1eff44eab86b0d51": true,
	},
	models.PageTemplateDomainDisabled: {
		"08b40e49ba8eddc63b1498e34d17b5bf87071c86bb78b7dbd21fcc7c97b73c96": true,
	},
	models.PageTemplateDomainUnconfigured: {
		"03bcff15ebe08a1e08d5efd4ef6698d909dccc7d1399cfadd9f3112ddc6a2bf6": true,
	},
}

// EnsureDefaults seeds any missing template rows with the baked-in
// default body, and moves a row still holding a retired built-in body
// (retiredDefaultBodies) to the current one; an edited row is never
// touched. Idempotent. Returns the count of rows inserted or moved.
func (r *pageTemplateRepo) EnsureDefaults(ctx context.Context) (int, error) {
	var existing []models.PageTemplate
	if err := r.db.WithContext(ctx).
		Model(&models.PageTemplate{}).
		Select("`key`", "content").
		Find(&existing).Error; err != nil {
		return 0, err
	}
	have := make(map[string]struct{}, len(existing))
	now := time.Now().UTC()
	seeded := 0
	for _, row := range existing {
		have[row.Key] = struct{}{}
		sum := sha256.Sum256([]byte(row.Content))
		if !retiredDefaultBodies[row.Key][hex.EncodeToString(sum[:])] {
			continue
		}
		// The content condition keeps an edit made since the read.
		res := r.db.WithContext(ctx).
			Model(&models.PageTemplate{}).
			Where("`key` = ? AND content = ?", row.Key, row.Content).
			Updates(map[string]any{"content": DefaultPageTemplateBody(row.Key), "updated_at": now})
		if res.Error != nil {
			return seeded, res.Error
		}
		seeded += int(res.RowsAffected)
	}

	for _, key := range models.AllPageTemplateKeys {
		if _, ok := have[key]; ok {
			continue
		}
		row := models.PageTemplate{Key: key, Content: DefaultPageTemplateBody(key), UpdatedAt: now}
		if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
			return seeded, err
		}
		seeded++
	}
	return seeded, nil
}

// DefaultPageTemplateBody returns the built-in default body for a
// known template key. Used by EnsureDefaults on first boot AND by
// the "Reset to default" UI action. Kept here rather than in the
// agent so operators see the same defaults regardless of which host
// serves the page.
//
// domain_default_index renders Go template placeholders {{.Domain}},
// {{.Username}}, {{.DocRoot}} expanded by the agent at write-time. Since
// GH #2422 nginx serves it for every site without an index file, so the
// built-in names only the domain. Error pages are static HTML.
func DefaultPageTemplateBody(key string) string {
	switch key {
	case models.PageTemplateDomainDefaultIndex:
		return branding.DomainDefaultIndex
	case models.PageTemplateDomainDisabled:
		return branding.DomainDisabled
	case models.PageTemplateDomainUnconfigured:
		return branding.DomainUnconfigured
	case models.PageTemplateError404:
		return branding.Error404
	case models.PageTemplateError403:
		return branding.Error403
	case models.PageTemplateError500:
		return branding.Error500
	}
	return ""
}
