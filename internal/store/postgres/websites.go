package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

const websiteSelectCols = `website_id, name, domain, share_id, user_id, team_id, created_by, recorder_enabled, replay_config, reset_at, created_at, updated_at`

func marshalReplayConfig(cfg domain.ReplayConfig) ([]byte, error) {
	if cfg == (domain.ReplayConfig{}) {
		cfg = domain.DefaultReplayConfig()
	} else {
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		cfg = cfg.Normalize()
	}
	return json.Marshal(cfg)
}

func unmarshalReplayConfig(raw []byte) (domain.ReplayConfig, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) {
		return domain.DefaultReplayConfig(), nil
	}
	var rawStruct struct {
		ReplayEnabled     *bool    `json:"replayEnabled"`
		HeatmapEnabled    *bool    `json:"heatmapEnabled"`
		SampleRate        *float64 `json:"sampleRate"`
		HeatmapSampleRate *float64 `json:"heatmapSampleRate"`
		MaskLevel         *string  `json:"maskLevel"`
		MaxDuration       *int     `json:"maxDuration"`
		BlockSelector     *string  `json:"blockSelector"`
	}
	if err := json.Unmarshal(trimmed, &rawStruct); err != nil {
		return domain.ReplayConfig{}, fmt.Errorf("unmarshal replay_config: %w", err)
	}
	cfg := domain.DefaultReplayConfig()
	if rawStruct.ReplayEnabled != nil {
		cfg.ReplayEnabled = *rawStruct.ReplayEnabled
	}
	if rawStruct.HeatmapEnabled != nil {
		cfg.HeatmapEnabled = *rawStruct.HeatmapEnabled
	}
	if rawStruct.SampleRate != nil {
		cfg.SampleRate = *rawStruct.SampleRate
	}
	if rawStruct.HeatmapSampleRate != nil {
		cfg.HeatmapSampleRate = *rawStruct.HeatmapSampleRate
	}
	if rawStruct.MaskLevel != nil {
		cfg.MaskLevel = *rawStruct.MaskLevel
	}
	if rawStruct.MaxDuration != nil {
		cfg.MaxDuration = *rawStruct.MaxDuration
	}
	if rawStruct.BlockSelector != nil {
		cfg.BlockSelector = *rawStruct.BlockSelector
	}
	return cfg.Normalize(), nil
}

func scanWebsite(scanner interface{ Scan(...any) error }) (domain.Website, error) {
	var w domain.Website
	var rawCfg []byte
	if err := scanner.Scan(
		&w.ID, &w.Name, &w.Domain, &w.ShareID, &w.UserID, &w.TeamID, &w.CreatedBy,
		&w.RecorderEnabled, &rawCfg, &w.ResetAt, &w.CreatedAt, &w.UpdatedAt,
	); err != nil {
		return domain.Website{}, err
	}
	cfg, err := unmarshalReplayConfig(rawCfg)
	if err != nil {
		return domain.Website{}, err
	}
	w.ReplayConfig = cfg
	return w, nil
}

func (s *Store) CreateWebsite(ctx context.Context, w domain.Website) error {
	rawCfg, err := marshalReplayConfig(w.ReplayConfig)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO websites (`+websiteSelectCols+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
	`, w.ID, w.Name, w.Domain, w.ShareID, w.UserID, w.TeamID, w.CreatedBy,
		w.RecorderEnabled, rawCfg, w.ResetAt, w.CreatedAt, w.UpdatedAt)
	return mapPGError(err)
}

func (s *Store) GetWebsiteByID(ctx context.Context, id uuid.UUID) (domain.Website, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+websiteSelectCols+`
		FROM websites WHERE website_id = $1
	`, id)
	w, err := scanWebsite(row)
	return w, mapPGError(err)
}

func (s *Store) ListAllWebsites(ctx context.Context) ([]domain.Website, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+websiteSelectCols+`
		FROM websites ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Website
	for rows.Next() {
		w, err := scanWebsite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) ListAccessibleWebsites(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleWebsite, error) {
	query := `
		SELECT w.website_id, w.name, w.domain, w.share_id, w.user_id, w.team_id, w.created_by,
		       w.recorder_enabled, w.replay_config, w.reset_at, w.created_at, w.updated_at,
		       COALESCE(t.name, ''),
		       COALESCE(tu.role, ''),
		       (p.website_id IS NOT NULL) AS pinned
		FROM websites w
		LEFT JOIN teams t ON t.team_id = w.team_id
		LEFT JOIN team_users tu ON tu.team_id = w.team_id AND tu.user_id = $1
		LEFT JOIN user_pinned_websites p ON p.website_id = w.website_id AND p.user_id = $1
		WHERE ($2::boolean = TRUE OR w.user_id = $1 OR tu.user_id IS NOT NULL)
		ORDER BY pinned DESC, (w.team_id IS NOT NULL) ASC, w.name ASC
	`
	rows, err := s.pool.Query(ctx, query, userID, isAdmin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.AccessibleWebsite
	for rows.Next() {
		var item domain.AccessibleWebsite
		var rawCfg []byte
		var teamName, teamRole string
		if err := rows.Scan(
			&item.Website.ID, &item.Website.Name, &item.Website.Domain, &item.Website.ShareID,
			&item.Website.UserID, &item.Website.TeamID, &item.Website.CreatedBy,
			&item.Website.RecorderEnabled, &rawCfg, &item.Website.ResetAt, &item.Website.CreatedAt, &item.Website.UpdatedAt,
			&teamName, &teamRole, &item.Pinned,
		); err != nil {
			return nil, err
		}
		cfg, err := unmarshalReplayConfig(rawCfg)
		if err != nil {
			return nil, err
		}
		item.Website.ReplayConfig = cfg
		if item.Website.TeamID != nil {
			item.WorkspaceType = "team"
			item.TeamName = teamName
			if teamRole != "" {
				item.EffectiveRole = teamRole
				item.CanManage = isAdmin || teamRole == string(domain.TeamRoleOwner) || teamRole == string(domain.TeamRoleManager)
			} else {
				item.EffectiveRole = string(domain.RoleAdmin)
				item.CanManage = true
			}
		} else {
			item.WorkspaceType = "personal"
			if item.Website.UserID != nil && *item.Website.UserID == userID {
				item.EffectiveRole = "owner"
				item.CanManage = true
			} else {
				item.EffectiveRole = string(domain.RoleAdmin)
				item.CanManage = true
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) ListWebsitesByTeam(ctx context.Context, teamID uuid.UUID) ([]domain.Website, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+websiteSelectCols+`
		FROM websites WHERE team_id = $1 ORDER BY name ASC
	`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Website
	for rows.Next() {
		w, err := scanWebsite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) UpdateWebsite(ctx context.Context, id uuid.UUID, name, domainName string, updatedAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE websites SET name = $2, domain = $3, updated_at = $4 WHERE website_id = $1
	`, id, name, domainName, updatedAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) ResetWebsite(ctx context.Context, id uuid.UUID, resetAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE websites SET reset_at = $2, updated_at = $2 WHERE website_id = $1
	`, id, resetAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) TransferWebsite(ctx context.Context, id uuid.UUID, newUserID, newTeamID *uuid.UUID, updatedAt time.Time) error {
	if (newUserID != nil) == (newTeamID != nil) {
		return domain.ErrValidation
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE websites SET user_id = $2, team_id = $3, updated_at = $4 WHERE website_id = $1
	`, id, newUserID, newTeamID, updatedAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) DeleteWebsite(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM websites WHERE website_id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) SetWebsitePinned(ctx context.Context, userID, websiteID uuid.UUID, pinned bool, now time.Time) error {
	if pinned {
		_, err := s.pool.Exec(ctx, `
			INSERT INTO user_pinned_websites (user_id, website_id, created_at)
			VALUES ($1, $2, $3)
			ON CONFLICT (user_id, website_id) DO NOTHING
		`, userID, websiteID, now)
		return mapPGError(err)
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM user_pinned_websites WHERE user_id = $1 AND website_id = $2`, userID, websiteID)
	return mapPGError(err)
}
