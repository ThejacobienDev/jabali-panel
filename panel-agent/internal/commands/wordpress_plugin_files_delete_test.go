package commands

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

const wordpressDeleteFixtureID = "6ca8be42-fec5-4cf2-873d-849d556a38d5"

type wordpressDeleteFixture struct {
	env        wordpressPluginFilesEnvironment
	p          wordpressPluginFilesParams
	path       string
	quarantine string
	state      *wordpressPluginFilesContext
	reads      int
}

func newWordPressDeleteFixture(t *testing.T) *wordpressDeleteFixture {
	t.Helper()
	root := t.TempDir()
	plugins := filepath.Join(root, "wp-content/plugins")
	q := filepath.Join(root, "private-captures")
	for _, dir := range []string{filepath.Join(plugins, "sample/assets"), q} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for file, data := range map[string]string{"sample/main.php": "<?php /* Plugin Name: Sample; Version: 1.2 */", "sample/assets/main.css": "body{}", "keep.php": "must survive"} {
		if err := os.WriteFile(filepath.Join(plugins, file), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	uid := os.Getuid()
	if uid == 0 {
		uid = 1001
		if err := filepath.WalkDir(plugins, func(path string, _ os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chown(path, uid, uid)
		}); err != nil {
			t.Fatal(err)
		}
	}
	parent, err := os.Open(plugins)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Close() })
	quarantine, err := os.Open(q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = quarantine.Close() })
	f := &wordpressDeleteFixture{path: plugins, quarantine: q, state: &wordpressPluginFilesContext{Root: root, Content: root + "/wp-content", PluginsRoot: plugins, MURoot: root + "/wp-content/mu-plugins", Active: []string{}, Plugins: []struct {
		File    string `json:"file"`
		Version string `json:"version"`
	}{{"sample/main.php", "1.2"}}}}
	f.p = wordpressPluginFilesParams{InstallID: "01H123456789ABCDEFGHJKMNPS", Contract: wordpressPluginFilesContract, RequestID: wordpressDeleteFixtureID, Slug: "sample", ExpectedVersion: "1.2", ConfirmFilesOnly: true}
	f.env = wordpressPluginFilesEnvironment{root: root, parent: parent, quarantine: quarantine, uid: uid, current: func() bool { return true }, read: func(context.Context) (*wordpressPluginFilesContext, error) { f.reads++; return f.state, nil }}
	return f
}

// Non-root CI can exercise the capture/state machine and syscall boundaries,
// but cannot prove root ownership against another UID. The privileged test
// below separately proves that property and explicitly skips without root.
func wordpressFixtureProtect(file *os.File) error { return unix.Fchmod(int(file.Fd()), 0o700) }

func (f *wordpressDeleteFixture) run() wordpressPluginFilesResult {
	return wordpressPluginFilesDeleteUsing(context.Background(), f.p, f.env, wordpressFixtureProtect, captureLifecycleEntry)
}

func TestWordPressPluginFilesDeleteBoundedCapture(t *testing.T) {
	f := newWordPressDeleteFixture(t)
	result := f.run()
	if !result.Removed || !result.FilesOnly || result.Version != "1.2" || result.RequestID != f.p.RequestID || result.Contract != wordpressPluginFilesContract {
		t.Fatalf("unexpected result: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(f.path, "sample")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plugin root was not removed")
	}
	if data, err := os.ReadFile(filepath.Join(f.path, "keep.php")); err != nil || string(data) != "must survive" {
		t.Fatal("unrelated plugin changed")
	}
	if _, err := os.Stat(filepath.Join(f.quarantine, f.p.RequestID, "entry")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("capture remains on success")
	}
	intent, err := os.ReadFile(filepath.Join(f.quarantine, f.p.RequestID, "intent.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record wordpressPluginFilesIntent
	if json.Unmarshal(intent, &record) != nil || record.Manifest == nil || record.Manifest.UID != uint32(f.env.uid) || record.Manifest.Mode&0o777 != 0o755 {
		t.Fatal("original directory metadata was not retained")
	}
	if _, err := os.Stat(filepath.Join(f.quarantine, f.p.RequestID, "complete.json")); err != nil {
		t.Fatal(err)
	}
}

func TestWordPressPluginFilesDeletePreflightHasNoEffects(t *testing.T) {
	cases := map[string]func(*testing.T, *wordpressDeleteFixture){
		"active":      func(_ *testing.T, f *wordpressDeleteFixture) { f.state.Active = []string{"sample/main.php"} },
		"version":     func(_ *testing.T, f *wordpressDeleteFixture) { f.p.ExpectedVersion = "older" },
		"multisite":   func(_ *testing.T, f *wordpressDeleteFixture) { f.state.Multisite = true },
		"custom root": func(_ *testing.T, f *wordpressDeleteFixture) { f.state.PluginsRoot += "-custom" },
		"duplicate plugin root": func(_ *testing.T, f *wordpressDeleteFixture) {
			f.state.Plugins = append(f.state.Plugins, f.state.Plugins[0])
			f.state.Plugins[1].File = "sample/second.php"
		},
		"missing confirmation": func(_ *testing.T, f *wordpressDeleteFixture) { f.p.ConfirmFilesOnly = false },
		"traversal":            func(_ *testing.T, f *wordpressDeleteFixture) { f.p.Slug = "../sample" },
		"symlink": func(t *testing.T, f *wordpressDeleteFixture) {
			if err := os.Symlink("../../keep.php", filepath.Join(f.path, "sample/link")); err != nil {
				t.Fatal(err)
			}
		},
		"hardlink": func(t *testing.T, f *wordpressDeleteFixture) {
			if err := os.Link(filepath.Join(f.path, "keep.php"), filepath.Join(f.path, "sample/hard")); err != nil {
				t.Fatal(err)
			}
		},
		"FIFO": func(t *testing.T, f *wordpressDeleteFixture) {
			if err := unix.Mkfifo(filepath.Join(f.path, "sample/pipe"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"existing writer": func(t *testing.T, f *wordpressDeleteFixture) {
			file, err := os.OpenFile(filepath.Join(f.path, "sample/main.php"), os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = file.Close() })
		},
		"oversized file": func(t *testing.T, f *wordpressDeleteFixture) {
			if err := os.Truncate(filepath.Join(f.path, "sample/main.php"), wordpressPluginMaxFileBytes+1); err != nil {
				t.Fatal(err)
			}
		},
		"too many entries": func(t *testing.T, f *wordpressDeleteFixture) {
			for i := 0; i < wordpressPluginMaxEntries; i++ {
				if _, err := os.MkdirTemp(filepath.Join(f.path, "sample"), "entry"); err != nil {
					t.Fatal(err)
				}
			}
		},
		"foreign UID": func(_ *testing.T, f *wordpressDeleteFixture) { f.env.uid++ },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := newWordPressDeleteFixture(t)
			change(t, f)
			result := f.run()
			if result.Code == "" || result.Removed {
				t.Fatalf("unexpected success %+v", result)
			}
			names, err := os.ReadDir(f.quarantine)
			if err != nil || len(names) != 0 {
				t.Fatal("preflight allocated an intent")
			}
			if _, err := os.Stat(filepath.Join(f.path, "sample")); err != nil {
				t.Fatal("preflight changed source")
			}
		})
	}
}

func TestWordPressPluginFilesDeleteRetainsUncertainCapture(t *testing.T) {
	for _, scenario := range []string{"source swap", "child swap", "active drift", "lease break", "protection failure", "lost scope", "native state failure"} {
		t.Run(scenario, func(t *testing.T) {
			f := newWordPressDeleteFixture(t)
			protect := wordpressFixtureProtect
			capture := func(parent *os.File, leaf string, job *os.File) error {
				if scenario == "source swap" {
					if err := os.Rename(filepath.Join(f.path, "sample"), filepath.Join(f.path, "saved-original")); err != nil {
						return err
					}
					if err := os.Mkdir(filepath.Join(f.path, "sample"), 0o755); err != nil {
						return err
					}
					if err := os.WriteFile(filepath.Join(f.path, "sample/replacement.txt"), []byte("retain me"), 0o644); err != nil {
						return err
					}
				}
				if err := captureLifecycleEntry(parent, leaf, job); err != nil {
					return err
				}
				entry := filepath.Join(f.quarantine, f.p.RequestID, "entry")
				if scenario == "child swap" {
					if err := os.Rename(filepath.Join(entry, "assets"), filepath.Join(f.path, "saved-assets")); err != nil {
						return err
					}
					if err := os.Mkdir(filepath.Join(entry, "assets"), 0o755); err != nil {
						return err
					}
				}
				if scenario == "lease break" {
					fd, err := unix.Open(filepath.Join(entry, "main.php"), unix.O_WRONLY|unix.O_NONBLOCK, 0)
					if err == nil {
						_ = unix.Close(fd)
						t.Fatal("write lease did not block writer")
					}
					if !errors.Is(err, unix.EWOULDBLOCK) {
						t.Fatal(err)
					}
				}
				if scenario == "lost scope" {
					f.env.current = func() bool { return false }
				}
				return nil
			}
			originalRead := f.env.read
			f.env.read = func(ctx context.Context) (*wordpressPluginFilesContext, error) {
				state, err := originalRead(ctx)
				if f.reads == 3 && scenario == "active drift" {
					copy := *state
					copy.Active = []string{"sample/main.php"}
					return &copy, nil
				}
				if f.reads == 3 && scenario == "native state failure" {
					return nil, errWordPressInventory
				}
				return state, err
			}
			if scenario == "protection failure" {
				protect = func(*os.File) error { return unix.EPERM }
			}
			// current is wrapped, because the environment is passed by value.
			current := true
			f.env.current = func() bool { return current }
			wrapped := capture
			capture = func(parent *os.File, leaf string, job *os.File) error {
				err := wrapped(parent, leaf, job)
				if scenario == "lost scope" {
					current = false
				}
				return err
			}
			result := wordpressPluginFilesDeleteUsing(context.Background(), f.p, f.env, protect, capture)
			if result.Code != "wp_plugin_delete_requires_review" || result.Removed {
				t.Fatalf("unexpected result %+v", result)
			}
			if _, err := os.Stat(filepath.Join(f.quarantine, f.p.RequestID, "entry")); err != nil {
				t.Fatal("uncertain capture was removed")
			}
			if _, err := os.Stat(filepath.Join(f.quarantine, f.p.RequestID, "complete.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("uncertain result recorded as complete")
			}
			if scenario == "source swap" {
				if _, err := os.Stat(filepath.Join(f.path, "saved-original/main.php")); err != nil {
					t.Fatal("original source changed")
				}
			}
		})
	}
}

func TestWordPressPluginFilesDeleteNeverReplaysExistingIntent(t *testing.T) {
	f := newWordPressDeleteFixture(t)
	job := filepath.Join(f.quarantine, f.p.RequestID)
	if err := os.Mkdir(job, 0o700); err != nil {
		t.Fatal(err)
	}
	if result := f.run(); result.Code != "wp_plugin_delete_requires_review" {
		t.Fatal(result)
	}
	if _, err := os.Stat(filepath.Join(f.path, "sample/main.php")); err != nil {
		t.Fatal("existing intent replayed capture")
	}
}

func TestWordPressPluginFilesProtectDirectoriesBeforeChildren(t *testing.T) {
	f := newWordPressDeleteFixture(t)
	var order []string
	protect := func(file *os.File) error { order = append(order, file.Name()); return wordpressFixtureProtect(file) }
	result := wordpressPluginFilesDeleteUsing(context.Background(), f.p, f.env, protect, captureLifecycleEntry)
	if !result.Removed || len(order) != 2 || order[0] != "entry" || order[1] != "assets" {
		t.Fatalf("incorrect protection order: %+v / %v", result, order)
	}
}

func TestWordPressPluginFilesPrivilegedDirectoryProtection(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root and another tenant UID to prove retained-dirfd isolation")
	}
	f := newWordPressDeleteFixture(t)
	file, err := os.Open(filepath.Join(f.path, "sample"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := protectWordPressPluginDirectory(file); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(os.Args[0], "-test.run=^TestWordPressPluginFilesRetainedFDHelper$")
	command.Env = append(os.Environ(), "YASEIR_PLUGIN_FD_TEST=1")
	command.ExtraFiles = []*os.File{file}
	command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(f.env.uid), Gid: uint32(f.env.uid)}}
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("retained FD bypass: %s %v", output, err)
	}
}

func TestWordPressPluginFilesRetainedFDHelper(t *testing.T) {
	if os.Getenv("YASEIR_PLUGIN_FD_TEST") != "1" {
		return
	}
	fd, err := unix.Openat(3, "outside-permission-check", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err == nil {
		_ = unix.Close(fd)
		t.Fatal("tenant retained dirfd bypassed frozen permissions")
	}
	if !errors.Is(err, unix.EACCES) {
		t.Fatal(err)
	}
}

func TestWordPressPluginFilesReadsRawActiveOption(t *testing.T) {
	if !strings.Contains(wordpressPluginFilesContextPHP, "SELECT option_value") || strings.Contains(wordpressPluginFilesContextPHP, "update_option") || strings.Contains(wordpressPluginFilesContextPHP, "uninstall_plugin") {
		t.Fatal("native state probe must remain read-only")
	}
}

func TestWordPressPluginFilesFinalProbeCannotOutliveNamespaceProof(t *testing.T) {
	for _, scenario := range []string{"recreated plugin", "changed parent", "recreated capture"} {
		t.Run(scenario, func(t *testing.T) {
			f := newWordPressDeleteFixture(t)
			original := f.env.read
			current := true
			f.env.current = func() bool { return current }
			f.env.read = func(ctx context.Context) (*wordpressPluginFilesContext, error) {
				state, err := original(ctx)
				if f.reads == 4 {
					switch scenario {
					case "recreated plugin":
						if err := os.Mkdir(filepath.Join(f.path, "sample"), 0o755); err != nil {
							t.Fatal(err)
						}
					case "changed parent":
						current = false
					case "recreated capture":
						if err := os.Mkdir(filepath.Join(f.quarantine, f.p.RequestID, "entry"), 0o700); err != nil {
							t.Fatal(err)
						}
					}
				}
				return state, err
			}
			if result := f.run(); result.Code != "wp_plugin_delete_requires_review" || result.Removed {
				t.Fatal(result)
			}
			if _, err := os.Stat(filepath.Join(f.quarantine, f.p.RequestID, "complete.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("final namespace drift published success")
			}
		})
	}
}

func TestWordPressPluginFilesStatusRechecksAfterNativeRead(t *testing.T) {
	for _, scenario := range []string{"recreated plugin", "changed parent", "recreated capture", "active plugin"} {
		t.Run(scenario, func(t *testing.T) {
			f := newWordPressDeleteFixture(t)
			if !f.run().Removed {
				t.Fatal("fixture deletion failed")
			}
			job, err := os.Open(filepath.Join(f.quarantine, f.p.RequestID))
			if err != nil {
				t.Fatal(err)
			}
			defer job.Close()
			current := true
			f.env.current = func() bool { return current }
			f.env.read = func(context.Context) (*wordpressPluginFilesContext, error) {
				switch scenario {
				case "recreated plugin":
					if err := os.Mkdir(filepath.Join(f.path, "sample"), 0o755); err != nil {
						t.Fatal(err)
					}
				case "changed parent":
					current = false
				case "recreated capture":
					if err := os.Mkdir(filepath.Join(job.Name(), "entry"), 0o700); err != nil {
						t.Fatal(err)
					}
				case "active plugin":
					f.state.Active = []string{"sample/main.php"}
				}
				return f.state, nil
			}
			if observeWordPressPluginFilesDeletion(context.Background(), f.env, job, "sample", "sample") {
				t.Fatal("status published stale absence")
			}
		})
	}
}
