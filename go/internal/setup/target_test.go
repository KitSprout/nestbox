package setup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// The stand-in of a new version's program is a script that runs this test
// binary with targetEnv set to what it is to do.
const targetEnv = "NBSET_TARGET"

const (
	targetOK          = "ok"
	targetFailsBackup = "fail-backup"
	targetFails       = "fail-convert"
	targetHangs       = "hang-convert"
	targetSignalled   = "signalled-convert"
	targetSilent      = "silent-convert"
)

// targetScript is the program of a new version that does what does says.
func targetScript(does string) string {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return "#!/bin/sh\n" + targetEnv + "='" + does + "' exec '" + exe + "' \"$@\"\n"
}

// The one setting of the stored data that the stand-in saves and converts, and
// the file its conversion adds.
const (
	dataBefore    = "data in its earlier form\n"
	dataConverted = "data in its new form\n"
	addedFile     = "config/added.toml"
)

func runTargetIfAsked() {
	does := os.Getenv(targetEnv)
	if does == "" {
		return
	}
	// The driver's end of standard input closes when the driver ends.
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(9)
	}()
	if err := target(does, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "trying it")
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func target(does string, args []string) error {
	if len(args) != 4 || args[0] != "switch" || args[2] != "--journal" || !filepath.IsAbs(args[3]) {
		return fmt.Errorf("called with %q", args)
	}
	what, lay := args[1], layout.Layout{Data: filepath.Dir(filepath.Dir(args[3]))}
	here, _ := os.Getwd()
	if a, _ := os.Stat(here); a == nil {
		return errors.New("no working folder")
	} else if b, err := os.Stat(lay.Data); err != nil || !os.SameFile(a, b) {
		return fmt.Errorf("run in %s", here)
	}
	if g, err := syscall.Getpgid(0); err != nil || g != os.Getpid() {
		return errors.New("not in a process group of its own")
	}
	release, err := fsx.TryLock(lay.SwitchLock())
	if err != nil {
		return err
	}
	defer release()
	j, err := switchlog.Read(args[3])
	if err != nil {
		return err
	}
	if j.Stage != what || j.Driver == nil || j.Driver.PID != os.Getppid() {
		return fmt.Errorf("the journal is at %s, driven by %v", j.Stage, j.Driver)
	}
	set := lay.BackupSet(j.Set)
	if what == switchlog.SaveData {
		stored := filepath.Join(set, "files", "config", "host.toml")
		if err := os.MkdirAll(filepath.Dir(stored), 0o700); err != nil {
			return err
		}
		b, err := os.ReadFile(lay.HostSettings())
		if err != nil {
			return err
		}
		if err := os.WriteFile(stored, b, 0o600); err != nil {
			return err
		}
		if does == targetFailsBackup {
			return errors.New("no space left on device")
		}
		return switchlog.WriteList(set, &switchlog.List{ID: j.Set, WrittenBy: j.To, At: switchlog.At(clock.Real().Now()),
			Versions: switchlog.Versions{Nestbox: j.From}, Files: []switchlog.File{{Path: "config/host.toml",
				Stored: "files/config/host.toml", Mode: "0600", Size: int64(len(b))}}, Absent: []string{addedFile}})
	}
	if err := os.WriteFile(filepath.Join(lay.Data, addedFile), nil, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(lay.HostSettings(), []byte(dataConverted), 0o600); err != nil {
		return err
	}
	switch does {
	case targetFails:
		return errors.New("folders.toml: entry 3 cannot be converted")
	case targetSignalled:
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		select {}
	case targetSilent:
		os.Exit(4)
	case targetHangs:
		fmt.Println("half of it is converted")
		select {}
	}
	return nil
}
