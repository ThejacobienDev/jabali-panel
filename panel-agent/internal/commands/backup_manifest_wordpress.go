package commands

import (
	"context"
	"encoding/json"
	"errors"
	"path"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/backup"
)

var errWordPressBackupProof = errors.New("WordPress backup proof unavailable")

// wordPressBackupArchive is the read-only part of the existing restic client.
type wordPressBackupArchive interface {
	Dump(context.Context, string, string) ([]byte, error)
	SnapshotPaths(context.Context, string) ([]string, error)
	SnapshotHasRegularFiles(context.Context, string, ...string) (bool, error)
}

func wordPressBackupManifestProof(ctx context.Context, archive wordPressBackupArchive, m *backup.AccountManifest, p backup.WordPressProofTarget) (backup.WordPressProof, error) {
	out := backup.WordPressProof{InstallID: p.InstallID, DatabaseID: p.DatabaseID}
	if !sedSafeULID(p.InstallID) || !sedSafeULID(p.DomainID) || !sedSafeULID(p.DatabaseID) ||
		!sedSafeULID(p.JobID) || !sedSafeULID(p.UserID) || !restoreDBNameRe.MatchString(p.DatabaseName) ||
		!canonicalServiceWebRoot(serviceFilesParams{UserID: p.UserID, Username: p.Username, Domain: p.Domain, DocRoot: p.DocRoot}) ||
		(p.Subdirectory != "" && !wordpressInventorySlot.MatchString(p.Subdirectory)) ||
		m.JobID != p.JobID || m.User.ID != p.UserID || m.User.Username != p.Username {
		return out, errWordPressBackupProof
	}
	var home, database, metadata *backup.ManifestStage
	for i := range m.Stages {
		stage := &m.Stages[i]
		switch stage.Name {
		case backup.StageHome:
			if home != nil {
				return out, errWordPressBackupProof
			}
			home = stage
		case backup.StageDB:
			if database != nil {
				return out, errWordPressBackupProof
			}
			database = stage
		case backup.StageMeta:
			if metadata != nil {
				return out, errWordPressBackupProof
			}
			metadata = stage
		}
	}
	// Warnings about optional account credentials do not decide whether
	// the captured install and database rows match this selective restore.
	if metadata == nil || metadata.Status != backup.StageStatusOK || !resticKeyIDRE.MatchString(metadata.SnapshotID) {
		return out, errWordPressBackupProof
	}
	metaRaw, err := archive.Dump(ctx, metadata.SnapshotID, "metadata.json")
	if err != nil || !wordPressBackupMetadataMatches(metaRaw, p) {
		return out, errWordPressBackupProof
	}

	if home != nil {
		out.HomeWarningCount = len(home.Warnings)
		out.HomeComplete = wordPressBackupStageOK(home)
	}
	if out.HomeComplete {
		root := path.Join(p.DocRoot, p.Subdirectory)
		sources, err := archive.SnapshotPaths(ctx, home.SnapshotID)
		if err != nil {
			return out, errWordPressBackupProof
		}
		if len(sources) == 1 && sources[0] == root {
			out.HomePathPresent, err = archive.SnapshotHasRegularFiles(ctx, home.SnapshotID,
				path.Join(root, "wp-load.php"), path.Join(root, "wp-config.php"))
			if err != nil {
				return out, errWordPressBackupProof
			}
		}
	}
	if database != nil {
		out.DatabaseWarningCount = len(database.Warnings)
	}
	if wordPressBackupStageOK(database) && len(database.Items) == 1 && database.Items[0] == p.DatabaseName {
		out.DatabaseComplete, err = archive.SnapshotHasRegularFiles(ctx, database.SnapshotID, "/"+p.DatabaseName+".sql")
		if err != nil {
			return out, errWordPressBackupProof
		}
	}
	return out, nil
}

func wordPressBackupStageOK(stage *backup.ManifestStage) bool {
	return stage != nil && stage.Status == backup.StageStatusOK && resticKeyIDRE.MatchString(stage.SnapshotID) && len(stage.Warnings) == 0
}

func wordPressBackupMetadataMatches(raw []byte, p backup.WordPressProofTarget) bool {
	var m backup.AccountMetadata
	if json.Unmarshal(raw, &m) != nil || m.User.ID != p.UserID || m.User.Username == nil || *m.User.Username != p.Username ||
		len(m.Domains) != 1 || len(m.AppInstalls) != 1 || len(m.Databases) != 1 {
		return false
	}
	d, a, b := m.Domains[0], m.AppInstalls[0], m.Databases[0]
	return d.ID == p.DomainID && d.Name == p.Domain && d.DocRoot == p.DocRoot &&
		a.ID == p.InstallID && a.DomainID == p.DomainID && a.Subdirectory == p.Subdirectory &&
		a.Status == "ready" && a.AppType == "wordpress" && a.DBID != nil && *a.DBID == p.DatabaseID &&
		b.ID == p.DatabaseID && b.Name == p.DatabaseName && b.Engine == "mariadb"
}
