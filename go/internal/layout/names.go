package layout

import (
	"path/filepath"
	"strings"
)

// Names are the files and folders that nestbox makes in the data location, as
// patterns of path.Match, by their paths in it; one that ends in "/" is a folder
// that goes with all it holds. In a place that holds a person's files too they
// tell which are nestbox's. The damaged databases beside the database, and what
// a write that was cut leaves beside a file, have names of their own for each
// (store, fsx).
func Names() []string {
	var l Layout // its paths are those in the data location
	const version = "[0-9]*.[0-9]*.[0-9]*"
	out := []string{
		l.Bin(), l.PluginMarket(),
		l.HostSettings(), l.FolderSettings(), l.RulesSettings(), l.Rejected() + "/*.toml", l.Removed() + "/*.toml",
		l.DB(), l.DBBackups() + "/daily-*.db*", l.DBBackups() + "/conversion-*.db*", l.BackupSet("set-*") + "/",
		l.Confirmed() + "/*.toml", l.Confirmed() + "/*.toml.form-*", l.ClaudeLinks() + "/",
		l.SwitchJournal(), l.SwitchJournal() + ".unreadable", l.SwitchLock(), l.S6KeeperEnv(),
		l.Secrets() + "/login-backup-*", l.SecretsBlocked() + "/", l.SecretsSources() + "/", l.ExtensionSecrets("") + "/",
		l.ExtensionsLock(), l.ExtensionsShared() + "/", l.Extension(".fetch-*") + "/",
		l.ExtensionRecord("*"), l.ExtensionLock("*"), l.ExtensionFailure("*"), l.ExtensionService("*"), l.ExtensionReport("*"),
		l.ExtensionVersion("*", "") + "/", l.ExtensionData("*") + "/", l.ExtensionDataPrev("*") + "*/", l.Extension("*") + "/data.swap/",
		l.Socket(), l.KeeperFile(), l.KeeperState(), l.KeeperLock(), l.RenewLock(), l.StatusJSON(), l.LogDebug(),
		l.Spool() + "/*.json", l.UsageDir() + "/", l.Tmp() + "/", l.Nest("") + "/",
		filepath.Dir(l.ClaudeExe(version)) + "/", l.NestboxDir(version) + "/", l.NestboxDir(".placing-*") + "/", l.NestboxVersionsLock(),
		l.ClaudeVersions() + "/.lock",
		l.HookLogs() + "/hooks-*.jsonl", l.HookLogs() + "/tools-*.jsonl", l.NestLogs("") + "/",
	}
	for _, log := range []string{l.WardenLog(), l.KeeperLog(), l.InstallLog(), l.SwitchLog()} {
		ext := filepath.Ext(log)
		out = append(out, log, strings.TrimSuffix(log, ext)+"-[0-9]*"+ext) // and its rotated copies
	}
	return out
}
