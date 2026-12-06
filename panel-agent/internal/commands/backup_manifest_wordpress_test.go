package commands

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/backup"
)

type wpArchiveFixture struct {
	meta      []byte
	sources   []string
	fileCalls int
}

func (f *wpArchiveFixture) Dump(context.Context, string, string) ([]byte, error) {
	return f.meta, nil
}

func (f *wpArchiveFixture) SnapshotPaths(context.Context, string) ([]string, error) {
	return f.sources, nil
}

func (f *wpArchiveFixture) SnapshotHasRegularFiles(context.Context, string, ...string) (bool, error) {
	f.fileCalls++
	return true, nil
}

func TestWordPressProofRequiresOwnedNarrowSnapshotAndDatabase(t *testing.T) {
	p := backup.WordPressProofTarget{
		JobID: strings.Repeat("A", 26), UserID: strings.Repeat("B", 26), Username: "alice",
		InstallID: strings.Repeat("C", 26), DomainID: strings.Repeat("D", 26), Domain: "example.com",
		DocRoot: "/home/alice/domains/example.com/public_html", Subdirectory: "wordpress",
		DatabaseID: strings.Repeat("E", 26), DatabaseName: "alice_wp",
	}
	for _, test := range []string{"bound", "wide", "warnings", "job mismatch", "database mismatch"} {
		t.Run(test, func(t *testing.T) {
			m := &backup.AccountManifest{JobID: p.JobID, User: backup.ManifestUser{ID: p.UserID, Username: p.Username}}
			for _, kind := range []string{backup.StageHome, backup.StageDB, backup.StageMeta} {
				m.Stages = append(m.Stages, backup.ManifestStage{Name: kind, Status: backup.StageStatusOK, SnapshotID: strings.Repeat("a", 64)})
			}
			m.Stages[1].Items = []string{p.DatabaseName}
			meta := backup.AccountMetadata{
				User:    backup.MetadataUser{ID: p.UserID, Username: &p.Username},
				Domains: []backup.MetadataDomain{{ID: p.DomainID, Name: p.Domain, DocRoot: p.DocRoot}},
				AppInstalls: []backup.MetadataAppInstall{{ID: p.InstallID, DomainID: p.DomainID, DBID: &p.DatabaseID,
					Subdirectory: p.Subdirectory, Status: "ready", AppType: "wordpress"}},
				Databases: []backup.MetadataDatabase{{ID: p.DatabaseID, Name: p.DatabaseName, Engine: "mariadb"}},
			}
			f := &wpArchiveFixture{sources: []string{p.DocRoot + "/wordpress"}}
			switch test {
			case "wide":
				f.sources[0] = p.DocRoot
			case "warnings":
				m.Stages[0].Warnings = []string{"private warning"}
				m.Stages[1].Warnings = []string{"another warning"}
			case "job mismatch":
				m.JobID = strings.Repeat("F", 26)
			case "database mismatch":
				meta.Databases[0].ID = strings.Repeat("F", 26)
			}
			f.meta, _ = json.Marshal(meta)
			out, err := wordPressBackupManifestProof(context.Background(), f, m, p)
			switch test {
			case "bound":
				if err != nil || !out.HomeComplete || !out.HomePathPresent || !out.DatabaseComplete || f.fileCalls != 2 {
					t.Fatalf("valid archive cannot be proven: %+v (%v)", out, err)
				}
			case "wide":
				if err != nil || !out.HomeComplete || out.HomePathPresent || !out.DatabaseComplete || f.fileCalls != 1 {
					t.Fatalf("a broader source can appear as WordPress-only: %+v (%v)", out, err)
				}
			case "warnings":
				if err != nil || out.HomeComplete || out.HomePathPresent || out.DatabaseComplete ||
					out.HomeWarningCount != 1 || out.DatabaseWarningCount != 1 || f.fileCalls != 0 {
					t.Fatalf("warnings hidden: %+v (%v)", out, err)
				}
			default:
				if err == nil || f.fileCalls != 0 {
					t.Fatal("archive identity drift allowed")
				}
			}
		})
	}
}
