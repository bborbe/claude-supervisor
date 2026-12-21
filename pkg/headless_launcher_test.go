// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// A headless child exec'd through its launcher must start exactly as a tab does:
// the script owns --model and --permission-mode, the wrapper hands both over as
// CC_MODEL / CC_PERMISSION_MODE. Without a launcher nothing may change.
var _ = ginkgo.Describe("headless launcher exec", func() {
	const (
		id        = "12121212-3434-4565-8787-909090909090"
		generated = "/tmp/generated.json"
	)

	ginkgo.Describe("buildArgs", func() {
		ginkgo.It("omits --model, --permission-mode and the extra mcp configs under a launcher", func() {
			args := buildArgs(id, SpawnOptions{
				Launcher:       "/usr/local/bin/cc-test",
				Model:          "opus",
				PermissionMode: "acceptEdits",
				MCPConfigs:     []string{"/tmp/launcher.json"},
			}, generated)
			gomega.Expect(args).NotTo(gomega.ContainElement("--model"))
			gomega.Expect(args).NotTo(gomega.ContainElement("--permission-mode"))
			gomega.Expect(args).NotTo(gomega.ContainElement("/tmp/launcher.json"))
			at := indexOf(args, "--mcp-config")
			gomega.Expect(at).To(gomega.BeNumerically(">=", 0))
			gomega.Expect(args[at+1]).To(gomega.Equal(generated))
			gomega.Expect(args[at+2]).To(gomega.Equal("--permission-prompt-tool"))
			gomega.Expect(args).To(gomega.ContainElements(
				"--print", "--input-format", "stream-json", "--session-id", id))
		})

		ginkgo.It("keeps the resume identity under a launcher", func() {
			const resumed = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
			args := buildArgs(id, SpawnOptions{Launcher: "/usr/local/bin/cc-test", Resume: resumed}, generated)
			gomega.Expect(indexOf(args, "--resume") + 1).To(gomega.Equal(indexOf(args, resumed)))
			gomega.Expect(args).NotTo(gomega.ContainElement("--session-id"))
		})

		ginkgo.It("is unchanged without a launcher", func() {
			args := buildArgs(id, SpawnOptions{
				Model:          "opus",
				PermissionMode: "acceptEdits",
				MCPConfigs:     []string{"/tmp/launcher.json"},
			}, generated)
			gomega.Expect(indexOf(args, "--model") + 1).To(gomega.Equal(indexOf(args, "opus")))
			gomega.Expect(indexOf(args, "--permission-mode") + 1).To(gomega.Equal(indexOf(args, "acceptEdits")))
			gomega.Expect(indexOf(args, "--mcp-config") + 2).To(gomega.Equal(indexOf(args, "/tmp/launcher.json")))
		})
	})

	ginkgo.Describe("launcherEnv", func() {
		ginkgo.It("returns the caller's env untouched without a launcher", func() {
			env := map[string]string{"A": "1"}
			gomega.Expect(launcherEnv(SpawnOptions{Env: env, Model: "opus"})).To(gomega.Equal(env))
		})

		ginkgo.It("always sets CC_PERMISSION_MODE, defaulting to the wrapper default", func() {
			env := launcherEnv(SpawnOptions{Launcher: "/bin/cc"})
			gomega.Expect(env).To(gomega.HaveKeyWithValue("CC_PERMISSION_MODE", DefaultPermissionMode))
			gomega.Expect(env).NotTo(gomega.HaveKey("CC_MODEL"))
		})

		// The launcher's own `auto` must never replace the resolved mode, and a
		// caller-supplied value is not the wrapper's decision either.
		ginkgo.It("overrides a caller CC_PERMISSION_MODE with the resolved mode", func() {
			callerEnv := map[string]string{"CC_PERMISSION_MODE": "bypassPermissions", "CC_EFFORT": "max"}
			env := launcherEnv(SpawnOptions{
				Launcher: "/bin/cc", PermissionMode: "acceptEdits", Env: callerEnv,
			})
			gomega.Expect(env).To(gomega.HaveKeyWithValue("CC_PERMISSION_MODE", "acceptEdits"))
			gomega.Expect(env).To(gomega.HaveKeyWithValue("CC_EFFORT", "max"))
			// The caller's map is persisted in the record, so it must not be mutated.
			gomega.Expect(callerEnv).To(gomega.HaveKeyWithValue("CC_PERMISSION_MODE", "bypassPermissions"))
		})

		ginkgo.It("sets CC_MODEL only for an explicit model", func() {
			env := launcherEnv(SpawnOptions{Launcher: "/bin/cc", Model: "claude-opus-5-5"})
			gomega.Expect(env).To(gomega.HaveKeyWithValue("CC_MODEL", "claude-opus-5-5"))
		})

		ginkgo.It("marks a launcher resume so the launcher skips the operator hand-resume hold", func() {
			env := launcherEnv(SpawnOptions{
				Launcher: "/bin/cc",
				Resume:   "1b6a7c3e-0000-4000-8000-000000000000",
			})
			gomega.Expect(env).To(gomega.HaveKeyWithValue("CC_SUPERVISOR_RESUME", "1"))
		})

		ginkgo.It("does not mark a fresh launcher spawn with the resume signal", func() {
			env := launcherEnv(SpawnOptions{Launcher: "/bin/cc"})
			gomega.Expect(env).NotTo(gomega.HaveKey("CC_SUPERVISOR_RESUME"))
		})
	})

	ginkgo.Describe("validateArgv", func() {
		ginkgo.It("refuses a relative launcher", func() {
			err := validateArgv(context.Background(), SpawnOptions{Launcher: "cc-private-deepseek"})
			gomega.Expect(stderrors.Is(err, ErrInvalidSpawnOptions)).To(gomega.BeTrue())
		})
	})

	ginkgo.Describe("ResolveLauncherPath", func() {
		ginkgo.It("returns empty for a name that is not on PATH", func() {
			gomega.Expect(ResolveLauncherPath("cc-definitely-not-on-path-4711")).To(gomega.BeEmpty())
		})

		ginkgo.It("returns empty for a script that is not executable", func() {
			path := filepath.Join(ginkgo.GinkgoT().TempDir(), "cc-plain")
			gomega.Expect(os.WriteFile(path, []byte("#!/bin/sh\n"), 0o600)).To(gomega.Succeed())
			gomega.Expect(ResolveLauncherPath(path)).To(gomega.BeEmpty())
		})

		ginkgo.It("returns an executable path as given", func() {
			path := filepath.Join(ginkgo.GinkgoT().TempDir(), "cc-exec")
			gomega.Expect(os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700)).To(gomega.Succeed())
			gomega.Expect(ResolveLauncherPath(path)).To(gomega.Equal(path))
		})
	})

	// Asserted on a REAL process: the binary exec'd, its argv and its env.
	ginkgo.Describe("startChild", func() {
		var dir, seen string

		ginkgo.BeforeEach(func() {
			dir = ginkgo.GinkgoT().TempDir()
			seen = filepath.Join(dir, "seen.txt")
			ginkgo.DeferCleanup(func() {
				left, _ := filepath.Glob(filepath.Join(os.TempDir(), "claude-wrapper-"+id+".mcp.json"))
				for _, path := range left {
					_ = os.Remove(path)
				}
			})
		})

		recorder := func(name, tag string) string {
			path := filepath.Join(dir, name)
			script := "#!/bin/sh\n{ echo 'BIN=" + tag + "'; " +
				"echo \"CC_MODEL=${CC_MODEL-unset}\"; " +
				"echo \"CC_PERMISSION_MODE=${CC_PERMISSION_MODE-unset}\"; " +
				"for a in \"$@\"; do echo \"ARG=$a\"; done; } > '" + seen + ".tmp'\n" +
				"mv '" + seen + ".tmp' '" + seen + "'\n"
			gomega.Expect(os.WriteFile(path, []byte(script), 0o700)).To(gomega.Succeed())
			return path
		}

		readSeen := func() []string {
			var lines []string
			gomega.Eventually(func() error {
				content, err := os.ReadFile(seen)
				if err != nil {
					return err
				}
				lines = strings.Split(strings.TrimSpace(string(content)), "\n")
				return nil
			}, "30s").Should(gomega.Succeed())
			return lines
		}

		newSupervisor := func(claudeBin string) *supervisor {
			return &supervisor{
				claudeBin: claudeBin,
				now:       libtime.NewCurrentDateTime(),
				store:     NewSessionStore(ginkgo.GinkgoT().TempDir()),
			}
		}

		ginkgo.It("execs the launcher with the mode in env and no --model or --permission-mode", func() {
			launcher := recorder("cc-test", "launcher")
			claude := recorder("claude", "claude")
			_, err := newSupervisor(claude).startChild(context.Background(), id, SpawnOptions{
				Cwd: dir, Launcher: launcher, PermissionMode: "acceptEdits",
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			lines := readSeen()
			gomega.Expect(lines).To(gomega.ContainElements(
				"BIN=launcher", "CC_PERMISSION_MODE=acceptEdits", "CC_MODEL=unset"))
			gomega.Expect(lines).NotTo(gomega.ContainElement("ARG=--model"))
			gomega.Expect(lines).NotTo(gomega.ContainElement("ARG=--permission-mode"))
			gomega.Expect(lines).To(gomega.ContainElement("ARG=--permission-prompt-tool"))
		})

		ginkgo.It("hands an explicit model over as CC_MODEL", func() {
			launcher := recorder("cc-test", "launcher")
			_, err := newSupervisor("/bin/false").startChild(context.Background(), id, SpawnOptions{
				Cwd: dir, Launcher: launcher, Model: "claude-opus-5-5",
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(readSeen()).To(gomega.ContainElements(
				"BIN=launcher", "CC_MODEL=claude-opus-5-5", "CC_PERMISSION_MODE="+DefaultPermissionMode))
		})

		ginkgo.It("execs the bare claude binary with --model and --permission-mode without a launcher", func() {
			claude := recorder("claude", "claude")
			_, err := newSupervisor(claude).startChild(context.Background(), id, SpawnOptions{
				Cwd: dir, Model: "claude-opus-5-5", PermissionMode: "acceptEdits",
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			lines := readSeen()
			gomega.Expect(lines).To(gomega.ContainElements("BIN=claude", "CC_PERMISSION_MODE=unset"))
			gomega.Expect(indexOf(lines, "ARG=--model") + 1).To(gomega.Equal(indexOf(lines, "ARG=claude-opus-5-5")))
			gomega.Expect(indexOf(lines, "ARG=--permission-mode") + 1).To(gomega.Equal(indexOf(lines, "ARG=acceptEdits")))
		})
	})

	ginkgo.Describe("RosterToolServer.headlessSpawnOptions", func() {
		const (
			deepseek  = "deepseek-v4-flash-max[1m]"
			taskTitle = "A Task"
		)
		var (
			ctx    context.Context
			dir    string
			server *RosterToolServer
		)

		writeScript := func(name string, mode os.FileMode, modeFlag string) string {
			path := filepath.Join(dir, name)
			gomega.Expect(os.WriteFile(path, []byte(
				"#!/bin/sh\nexec claude --model \""+deepseek+"\""+modeFlag+" --mcp-config="+dir+"/mcp.json \"$@\"\n"), mode)).
				To(gomega.Succeed())
			return path
		}

		// writeLauncher writes a launcher that reads CC_PERMISSION_MODE, as every
		// cc-* launcher does since bborbe/scripts v0.23.0.
		writeLauncher := func(name string, mode os.FileMode) string {
			return writeScript(name, mode, ` --permission-mode "${CC_PERMISSION_MODE:-auto}"`)
		}

		serverWith := func(launcher string) *RosterToolServer {
			return &RosterToolServer{
				Vaults: &fakeVaults{vaults: []Vault{{
					Name: "test-vault", Path: dir, WorkerLauncher: launcher,
				}}},
				VaultAPI: &fakeVaultTaskRows{},
			}
		}

		ginkgo.BeforeEach(func() {
			ctx = context.Background()
			dir = ginkgo.GinkgoT().TempDir()
		})

		ginkgo.It("carries the resolved launcher and no parsed model or mcp configs", func() {
			launcher := writeLauncher("cc-test", 0o700)
			server = serverWith(launcher)
			options := server.headlessSpawnOptions(ctx, spawnAgentArgs{Vault: "test-vault"}, dir, "acceptEdits", "test-vault")
			gomega.Expect(options.Launcher).To(gomega.Equal(launcher))
			gomega.Expect(options.Model).To(gomega.BeEmpty())
			gomega.Expect(options.MCPConfigs).To(gomega.BeNil())
			gomega.Expect(options.PermissionMode).To(gomega.Equal("acceptEdits"))
		})

		ginkgo.It("defaults an omitted role to agent so the record carries the ledger's role", func() {
			server = serverWith(writeLauncher("cc-test", 0o700))
			options := server.headlessSpawnOptions(ctx, spawnAgentArgs{Vault: "test-vault"}, dir, "auto", "test-vault")
			gomega.Expect(options.Role).To(gomega.Equal(RoleAgent))
		})

		ginkgo.It("keeps an explicit role", func() {
			server = serverWith(writeLauncher("cc-test", 0o700))
			options := server.headlessSpawnOptions(ctx, spawnAgentArgs{Vault: "test-vault", Role: RoleManager}, dir, "auto", "test-vault")
			gomega.Expect(options.Role).To(gomega.Equal(RoleManager))
		})

		ginkgo.It("keeps the caller's explicit model as the override", func() {
			server = serverWith(writeLauncher("cc-test", 0o700))
			options := server.headlessSpawnOptions(ctx, spawnAgentArgs{
				Vault: "test-vault", Model: "claude-opus-5-5",
			}, dir, "auto", "test-vault")
			gomega.Expect(options.Model).To(gomega.Equal("claude-opus-5-5"))
		})

		ginkgo.It("prefers the task's own launcher over the vault's", func() {
			vaultLauncher := writeLauncher("cc-vault", 0o700)
			taskLauncher := writeLauncher("cc-task", 0o700)
			server = serverWith(vaultLauncher)
			server.VaultAPI = taskRows("test-vault", VaultAPIRow{
				Title: taskTitle, Vault: "test-vault", Launcher: taskLauncher,
			})
			options := server.headlessSpawnOptions(ctx, spawnAgentArgs{
				Vault: "test-vault", Task: taskTitle,
			}, dir, "auto", "test-vault")
			gomega.Expect(options.Launcher).To(gomega.Equal(taskLauncher))
		})

		// spawn_agent env: was silently dropped on this path — the tab and A2A
		// paths carried it, the headless one did not, so a caller's CC_EFFORT
		// override never reached the launcher's `${CC_EFFORT:-high}`.
		ginkgo.It("carries the caller's env to the child", func() {
			server = serverWith(writeLauncher("cc-test", 0o700))
			options := server.headlessSpawnOptions(ctx, spawnAgentArgs{
				Vault: "test-vault", Env: map[string]string{"CC_EFFORT": "low"},
			}, dir, "auto", "test-vault")
			gomega.Expect(options.Env).To(gomega.Equal(map[string]string{"CC_EFFORT": "low"}))
			gomega.Expect(launcherEnv(options)).To(gomega.HaveKeyWithValue("CC_EFFORT", "low"))
		})

		// A launcher that never reads CC_PERMISSION_MODE would start its worker in
		// its own default while the reply reports the wrapper's mode.
		ginkgo.It("falls back to bare claude when the launcher does not read CC_PERMISSION_MODE", func() {
			gomega.Expect(os.WriteFile(filepath.Join(dir, "mcp.json"), []byte("{}"), 0o600)).To(gomega.Succeed())
			server = serverWith(writeScript("cc-old", 0o700, ` --permission-mode "${PERMISSION_MODE:-auto}"`))
			options := server.headlessSpawnOptions(ctx, spawnAgentArgs{Vault: "test-vault"}, dir, "acceptEdits", "test-vault")
			gomega.Expect(options.Launcher).To(gomega.BeEmpty())
			gomega.Expect(options.Model).To(gomega.Equal(deepseek))
			gomega.Expect(options.MCPConfigs).To(gomega.Equal([]string{dir + "/mcp.json"}))
			gomega.Expect(options.PermissionMode).To(gomega.Equal("acceptEdits"))
		})

		ginkgo.It("ExecLauncherPath refuses a launcher without CC_PERMISSION_MODE and takes one with it", func() {
			gomega.Expect(ExecLauncherPath(writeScript("cc-old", 0o700, ""))).To(gomega.BeEmpty())
			with := writeLauncher("cc-new", 0o700)
			gomega.Expect(ExecLauncherPath(with)).To(gomega.Equal(with))
		})

		ginkgo.It("ExecLauncherPath refuses a launcher that names CC_PERMISSION_MODE only in a comment or prose", func() {
			for name, body := range map[string]string{
				// A real expansion, but on a comment line: only the comment strip rejects it.
				"cc-comment": "#!/bin/sh\n# todo: --permission-mode \"${CC_PERMISSION_MODE}\"\nexec claude \"$@\"\n",
				// The bare name with no expansion: the reference match rejects it.
				"cc-prose": "#!/bin/sh\necho CC_PERMISSION_MODE\nexec claude \"$@\"\n",
			} {
				path := filepath.Join(dir, name)
				gomega.Expect(os.WriteFile(path, []byte(body), 0o700)).To(gomega.Succeed())
				gomega.Expect(ExecLauncherPath(path)).To(gomega.BeEmpty(), name)
			}
		})

		ginkgo.It("falls back to the parsed model and mcp configs when the launcher cannot be exec'd", func() {
			gomega.Expect(os.WriteFile(filepath.Join(dir, "mcp.json"), []byte("{}"), 0o600)).To(gomega.Succeed())
			server = serverWith(writeLauncher("cc-test", 0o600))
			options := server.headlessSpawnOptions(ctx, spawnAgentArgs{Vault: "test-vault"}, dir, "auto", "test-vault")
			gomega.Expect(options.Launcher).To(gomega.BeEmpty())
			gomega.Expect(options.Model).To(gomega.Equal(deepseek))
			gomega.Expect(options.MCPConfigs).To(gomega.Equal([]string{dir + "/mcp.json"}))
		})
	})
})
