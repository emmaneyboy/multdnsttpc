using System.IO;
using System.Windows.Threading;
using MultDnstt.Models;
using MultDnstt.Services;
using MultDnstt.ViewModels;

namespace MultDnstt.SmokeTests;

/// <summary>
/// Headless integration tests for the PC client's backend: repository
/// persistence, engine config generation, profile export/import, ViewModel
/// state operations, system proxy backup/restore (opt-in) and the live
/// engine-sidecar lifecycle through ConnectionManager.
/// </summary>
internal static class Program
{
    private static int _passed;
    private static int _failed;

    [STAThread]
    private static int Main(string[] args)
    {
        var runRegistryTest = args.Contains("--proxy-registry") || Environment.GetEnvironmentVariable("MULTDNSTT_TEST_PROXY") == "1";
        var tests = new List<(string Name, Func<Task> Run)>
        {
            ("repository roundtrip", TestRepositoryRoundtrip),
            ("engine config factory", TestEngineConfigFactory),
            ("profile export / import helpers", TestProfileTransfer),
            ("view model state operations", TestViewModelOperations),
            ("import merge semantics", TestImportMerge),
            ("hotshare config, transport presets and URL builder", TestHotshareConfigAndPresets),
            ("engine sidecar lifecycle + reconcile + telemetry", TestEngineLifecycle),
        };
        if (runRegistryTest) tests.Add(("system proxy apply/restore (registry)", TestSystemProxyRegistry));

        foreach (var (name, run) in tests)
        {
            try
            {
                run().GetAwaiter().GetResult();
                _passed++;
                Console.WriteLine($"PASS  {name}");
            }
            catch (Exception ex)
            {
                _failed++;
                Console.WriteLine($"FAIL  {name}: {ex.Message}");
                Console.WriteLine(ex.StackTrace);
            }
        }
        Console.WriteLine($"\n{_passed} passed, {_failed} failed");
        return _failed == 0 ? 0 : 1;
    }

    private static void Assert(bool condition, string message)
    {
        if (!condition) throw new Exception("assertion failed: " + message);
    }

    private static string TempStatePath(string tag)
    {
        var dir = Path.Combine(Path.GetTempPath(), "multdnstt-tests", tag + "-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(dir);
        return Path.Combine(dir, "state.json");
    }

    // ------------------------------------------------------------------
    private static async Task TestRepositoryRoundtrip()
    {
        var path = TempStatePath("repo");
        var repo = new AppRepository(path);
        await repo.MutateAsync(s =>
        {
            s.Profiles.Add(new Profile { Name = "P1", Domain = "t.example.com", PublicKey = "aa", SshHost = "127.0.0.1" });
            s.Settings.Strategy = "adaptive";
            s.Settings.SocksPort = 12345;
            s.Clones.Add(new CloneSpec { Name = "c1", ProfileId = s.Profiles[0].Id });
        });
        Assert(File.Exists(path), "state file written");

        var reloaded = new AppRepository(path);
        Assert(reloaded.State.Profiles.Count == 1 && reloaded.State.Profiles[0].Name == "P1", "profile persisted");
        Assert(reloaded.State.Settings.Strategy == "adaptive", "strategy persisted");
        Assert(reloaded.State.Settings.SocksPort == 12345, "socks port persisted");
        Assert(reloaded.State.Clones.Count == 1, "clone persisted");
        Assert(reloaded.State.Resolvers.Count == 10, "default resolvers seeded");

        // Missing file -> defaults
        var fresh = new AppRepository(TempStatePath("fresh"));
        Assert(fresh.State.Profiles.Count == 0 && fresh.State.Resolvers.Count == 10, "fresh state defaults");
        Assert(fresh.State.Settings.TrafficMode == "proxy" && fresh.State.Settings.CloseToTray, "PC defaults present");
        await Task.CompletedTask;
    }

    private static Task TestEngineConfigFactory()
    {
        var state = new AppState();
        var r1 = new ResolverEntry { Id = "r1", Name = "CF", Address = "1.1.1.1:53", Type = "udp" };
        var r2 = new ResolverEntry { Id = "r2", Name = "Disabled", Address = "9.9.9.9:53", Type = "udp", Enabled = false };
        state.Resolvers = new List<ResolverEntry> { r1, r2 };
        var (okEmpty, _, errEmpty) = EngineConfigFactory.Build(state);
        Assert(!okEmpty && errEmpty != null, "no clones -> error");

        var profile = new Profile
        {
            Id = "p1", Name = "Amsterdam", Domain = "t.example.com", PublicKey = "0xABCDEF",
            SshHost = "127.0.0.1", SshPort = 22, SshUser = "", SshPassword = "pw",
        };
        state.Profiles.Add(profile);
        state.Clones.Add(new CloneSpec { Id = "c1", Name = "", ProfileId = "p1" });
        state.Settings.SocksPort = 100;              // clamped to 1024
        state.Settings.MaxConns = 999999;            // clamped to 4096
        state.Settings.Strategy = "bogus";           // engine normalizes, factory passes through
        var (ok, json, err) = EngineConfigFactory.Build(state);
        Assert(ok && json != null, "config built: " + err);
        Assert(json!.Contains("\"socksPort\":1024"), "socks port clamped in JSON");
        Assert(json.Contains("\"publicKey\":\"abcdef\""), "0x prefix stripped and lower-cased");
        Assert(json.Contains("\"sshUser\":\"root\""), "empty ssh user falls back to root");
        Assert(json.Contains("\"name\":\"Amsterdam\""), "blank clone name falls back to profile name");
        Assert(!json.Contains("9.9.9.9"), "disabled resolver excluded");

        // Overrides
        var resolved = EngineConfigFactory.Resolve(state)[0];
        resolved.Spec.Overrides = new CloneOverrides { Domain = " o.example.com ", SshPort = 2222, SshPassword = "override" };
        var resolved2 = EngineConfigFactory.Resolve(state)[0];
        Assert(resolved2.Domain == "o.example.com" && resolved2.SshPort == 2222 && resolved2.SshPassword == "override", "overrides applied");
        Assert(resolved2.Resolvers.Count == 1 && resolved2.Resolvers[0].Id == "r1", "resolver pool");

        // Profile with explicit resolver list
        profile.ResolverIds = new List<string> { "r2", "r1" };
        resolved.Spec.ResolverIds = new List<string> { "r2", "r1" };
        var resolved3 = EngineConfigFactory.Resolve(state)[0];
        Assert(resolved3.Resolvers.Count == 1 && resolved3.Resolvers[0].Id == "r1", "disabled resolver filtered from profile list");

        // Missing profile -> problem
        state.Clones.Add(new CloneSpec { Id = "c2", Name = "orphan", ProfileId = "missing" });
        var problems = EngineConfigFactory.ProblemSummary(state);
        Assert(problems.Count == 1 && problems[0].Contains("Parent profile was deleted"), "problem summary for orphan clone");

        // Clone-level resolver ids override profile list
        resolved.Spec.ResolverIds = new List<string> { "r1" };
        Assert(EngineConfigFactory.Resolve(state)[0].Resolvers.Count == 1, "clone resolver ids override profile ids");
        return Task.CompletedTask;
    }

    private static Task TestProfileTransfer()
    {
        var repo = new AppRepository(TempStatePath("transfer"));
        var p = new Profile { Name = "Share me", Domain = "s.example.com", PublicKey = "deadbeef", SshPassword = "secret" };
        var json = repo.ExportProfilesJson(new[] { p });
        Assert(json.Contains("\"kind\": \"profile-export\"") || json.Contains("\"kind\":\"profile-export\""), "export kind");
        Assert(!json.Contains("clones") && !json.Contains("settings"), "export has no clones/settings");

        var share = repo.ProfileShareString(new[] { p });
        Assert(share.StartsWith("multdnstt://profile/"), "share prefix");
        var (ok, payload, err) = repo.DecodeProfiles(share);
        Assert(ok && payload != null && payload.Profiles.Count == 1 && payload.Profiles[0].SshPassword == "secret", "share decode: " + err);
        Assert(payload!.Resolvers.Count == 0, "profile export carries no resolvers");

        // Base64 standard alphabet / padding tolerance
        var raw = repo.ExportProfilesJson(new[] { p });
        var std = "multdnstt://profile/" + Convert.ToBase64String(System.Text.Encoding.UTF8.GetBytes(raw));
        Assert(repo.DecodeProfiles(std).Ok, "standard base64 accepted");
        var unpadded = "multdnstt://profile/" + Convert.ToBase64String(System.Text.Encoding.UTF8.GetBytes(raw)).TrimEnd('=').Replace('+', '-').Replace('/', '_');
        Assert(repo.DecodeProfiles(unpadded).Ok, "unpadded base64url accepted");

        // Legacy full backup: profiles + resolvers returned
        var legacy = Json.Serialize(new AppBackup
        {
            State = new AppState
            {
                Profiles = new List<Profile> { p },
                Resolvers = new List<ResolverEntry> { new() { Id = "legacy-r", Address = "1.0.0.1:53" } },
            },
        });
        var legacyDecoded = repo.DecodeProfiles(legacy);
        Assert(legacyDecoded.Ok && legacyDecoded.Payload!.Profiles.Count == 1 && legacyDecoded.Payload.Resolvers.Count == 1, "legacy backup decode");
        var legacyShare = "multdnstt://config/" + Convert.ToBase64String(System.Text.Encoding.UTF8.GetBytes(legacy)).Replace('+', '-').Replace('/', '_').TrimEnd('=');
        Assert(repo.DecodeProfiles(legacyShare).Ok, "legacy config share string");

        // Raw AppState
        Assert(repo.DecodeProfiles(Json.Serialize(new AppState { Profiles = new List<Profile> { p } })).Ok, "raw state decode");

        // Garbage
        Assert(!repo.DecodeProfiles("{not json").Ok, "garbage rejected");
        Assert(!repo.DecodeProfiles("{\"foo\":1}").Ok, "object without profiles rejected");
        return Task.CompletedTask;
    }

    private static (MainViewModel Vm, EngineProcess Engine, ConnectionManager Conn, TelemetryService Telemetry, LogStore Logs, SystemProxyService Proxy) BuildVm(string tag)
    {
        var _ = Dispatcher.CurrentDispatcher; // MainViewModel needs a dispatcher on the current thread
        var repo = new AppRepository(TempStatePath(tag));
        var logs = new LogStore();
        var proxy = new SystemProxyService(Path.Combine(Path.GetDirectoryName(repo.StatePath)!, "proxy_backup.json"));
        var engine = new EngineProcess();
        var conn = new ConnectionManager(engine, proxy, logs);
        var telemetry = new TelemetryService(engine, logs);
        var vm = new MainViewModel(repo, engine, conn, telemetry, logs, proxy);
        return (vm, engine, conn, telemetry, logs, proxy);
    }

    private static async Task TestViewModelOperations()
    {
        var (vm, engine, conn, telemetry, logs, _) = BuildVm("vm");
        using var _engine = engine;
        telemetry.Dispose();
        vm.Dispose();

        var p = new Profile { Name = "Alpha", Domain = "a.example.com", PublicKey = new string('0', 64) };
        await vm.SaveProfileAsync(p);
        Assert(vm.State.Profiles.Count == 1 && vm.State.ActiveProfileId == p.Id, "profile saved + active");
        await vm.DuplicateProfileAsync(p.Id);
        Assert(vm.State.Profiles.Count == 2 && vm.State.Profiles[1].Id != p.Id, "profile duplicated");
        Assert(System.Text.RegularExpressions.Regex.IsMatch(vm.State.Profiles[1].Name, @"^Alpha-[0-9a-f]{10}$"),
            "duplicate profile uses standard name-<hash> suffix, got " + vm.State.Profiles[1].Name);

        // Naming helpers: <slug>-<10 hex>, never counters or "copy"
        Assert(MainViewModel.Slug("Amsterdam A") == "amsterdam-a", "slug lower-cases and joins with dashes");
        Assert(MainViewModel.Slug("  ") == "tunnel", "empty slug falls back");
        var generated = MainViewModel.SessionName("Amsterdam A");
        Assert(System.Text.RegularExpressions.Regex.IsMatch(generated, @"^amsterdam-a-[0-9a-f]{10}$"), "session name pattern: " + generated);
        Assert(MainViewModel.BaseSessionName(generated) == "amsterdam-a", "session suffix stripped for duplicates");

        await vm.AddClonesAsync(p.Id, 3);
        var clones = vm.State.Clones.Where(c => c.ProfileId == p.Id).ToList();
        Assert(clones.Count == 3, "3 tunnels added");
        Assert(clones.All(c => System.Text.RegularExpressions.Regex.IsMatch(c.Name, @"^alpha-[0-9a-f]{10}$")), "tunnel names follow alpha-<hash>: " + string.Join(", ", clones.Select(c => c.Name)));
        Assert(clones.Select(c => c.Name).Distinct().Count() == 3, "tunnel names unique");
        // Distributed resolver picks: the 3 tunnels should not all share the same preferred resolver.
        Assert(clones.Select(c => c.ResolverIds[0]).Distinct().Count() > 1, "resolver picks distributed");
        Assert(clones.All(c => c.ResolverIds.Count == 10), "fallback pool keeps all resolvers");
        Assert(vm.CloneRows.Count == 3 && vm.CloneRows[0].StateLabel == "Stopped", "tunnel rows formatted");

        await vm.AddClonesFromActiveAsync(2);
        Assert(vm.State.Clones.Count == 5, "+2 from active");

        var target = vm.State.Clones[0];
        var before = target.ResolverIds[0];
        await vm.ReshuffleCloneResolverAsync(target.Id);
        Assert(target.ResolverIds[0] != before && target.ResolverIds.Count == 10, "reshuffle picks a different preferred resolver");
        Assert(target.ResolverIds.Contains(before), "old resolver stays as fallback");

        await vm.DuplicateCloneAsync(target.Id);
        var duplicate = vm.State.Clones.FirstOrDefault(c => c.Id != target.Id && c.Name != target.Name && c.Name.StartsWith("alpha-"));
        Assert(vm.State.Clones.Count == 6 && duplicate != null, "tunnel duplicate created");
        Assert(duplicate != null && System.Text.RegularExpressions.Regex.IsMatch(duplicate.Name, @"^alpha-[0-9a-f]{10}$") && duplicate.Name != target.Name,
            "duplicate tunnel name is base-<hash>, got " + duplicate?.Name);
        await vm.SetCloneEnabledAsync(target.Id, false);
        Assert(!vm.State.Clones[0].Enabled, "tunnel disabled");

        // Edit clone
        var edited = vm.State.Clones[1].Clone();
        edited.Name = "Renamed";
        edited.Priority = 3;
        await vm.UpdateCloneAsync(edited);
        Assert(vm.State.Clones[1].Name == "Renamed" && vm.State.Clones[1].Priority == 3, "clone updated");

        // Resolvers: presets are all present by default, delete one resolver removes references
        Assert(vm.AvailablePresets().Count == 0, "all presets present by default");
        var custom = new ResolverEntry { Id = "custom1", Name = "My DNS", Address = "10.0.0.1:53", Type = "udp" };
        await vm.SaveResolverAsync(custom);
        var prof = vm.State.Profiles[0];
        prof.ResolverIds.Add("custom1");
        await vm.SetResolverEnabledAsync("custom1", false);
        Assert(!vm.State.Resolvers.First(r => r.Id == "custom1").Enabled, "resolver disabled");
        await vm.DeleteResolverAsync("custom1");
        Assert(vm.State.Resolvers.All(r => r.Id != "custom1"), "resolver deleted");
        Assert(vm.State.Profiles.All(x => !x.ResolverIds.Contains("custom1")), "resolver removed from profiles");
        Assert(vm.State.Clones.All(c => !c.ResolverIds.Contains("custom1")), "resolver removed from clones");

        // Delete one resolver then quick preset should offer it again
        await vm.DeleteResolverAsync("preset-quad9-udp");
        Assert(vm.AvailablePresets().Any(x => x.Id == "preset-quad9-udp"), "deleted preset offered again");
        await vm.AddPresetsAsync(vm.AvailablePresets().Where(x => x.Id == "preset-quad9-udp"));
        Assert(vm.State.Resolvers.Any(r => r.Address == "9.9.9.9:53"), "preset re-added with a fresh id");

        // Delete clones for one profile only / all
        await vm.DeleteClonesForProfileAsync(p.Id);
        Assert(vm.State.Clones.All(c => c.ProfileId != p.Id) && vm.State.Clones.Count == 0, "clones cleared for profile, profiles kept");

        // Delete profile
        await vm.DeleteProfileAsync(p.Id);
        Assert(vm.State.Profiles.All(x => x.Id != p.Id), "profile deleted");

        // Message event + log store
        vm.ShowMessage("hello");
        logs.Local("info", "test", "message one");
        logs.Local("error", "test", "message two");
        Assert(vm.LogRows.Count == 2 && vm.LogRows[0].Level == "error", "log rows newest first");
        vm.LogLevelFilter = "error";
        Assert(vm.LogRows.Count == 1, "log level filter");
        vm.LogLevelFilter = "debug"; vm.LogQuery = "one";
        Assert(vm.LogRows.Count == 1 && vm.LogRows[0].LineText.Contains("message one"), "log query filter");
        logs.Clear();
        vm.LogQuery = "";
        Assert(vm.LogRows.Count == 0, "logs cleared");
        Assert(vm.Logs.ExportText("error") == "", "export empty");
        await Task.CompletedTask;
    }

    private static async Task TestImportMerge()
    {
        var (vm, engine, conn, telemetry, logs, _) = BuildVm("import");
        using var _engine = engine;
        telemetry.Dispose();

        var seeded = new Profile { Name = "Existing", Domain = "e.example.com", PublicKey = "11" };
        await vm.SaveProfileAsync(seeded);

        // Profile export with the same id and name -> gets new id and renamed "(2)".
        var exportJson = Json.Serialize(new ProfileExport
        {
            Profiles = new List<Profile>
            {
                new() { Id = seeded.Id, Name = "Existing", Domain = "dup.example.com", PublicKey = "22", SshPassword = "s" },
                new() { Id = "new-id", Name = "Fresh", Domain = "f.example.com", PublicKey = "33" },
            },
        });
        await vm.ImportProfilesAsync(exportJson);
        Assert(vm.State.Profiles.Count == 3, "existing kept + 2 imported");
        Assert(vm.State.Profiles[0].Id == seeded.Id && vm.State.Profiles[0].Domain == "e.example.com", "existing untouched");
        Assert(vm.State.Profiles[1].Id != seeded.Id && System.Text.RegularExpressions.Regex.IsMatch(vm.State.Profiles[1].Name, @"^Existing-[0-9a-f]{10}$"),
            "name collision resolved with standard hash suffix, got " + vm.State.Profiles[1].Name);
        Assert(vm.State.Profiles[2].Id == "new-id" && vm.State.Profiles[2].Name == "Fresh", "non-colliding import keeps id");

        // Legacy backup with resolvers referenced by imported profile.
        var legacy = Json.Serialize(new AppBackup
        {
            State = new AppState
            {
                Profiles = new List<Profile>
                {
                    new() { Id = "lp", Name = "Legacy", Domain = "l.example.com", PublicKey = "44", ResolverIds = new List<string> { "lr1", "preset-cloudflare-udp" } },
                },
                Resolvers = new List<ResolverEntry>
                {
                    new() { Id = "lr1", Name = "Legacy DNS", Address = "1.1.1.1:53", Type = "udp" }, // same as existing Cloudflare -> mapped
                    new() { Id = "lr2", Name = "New DNS", Address = "8.8.8.8:53", Type = "udp", Enabled = true },
                },
            },
        });
        var beforeCount = vm.State.Resolvers.Count;
        await vm.ImportProfilesAsync("multdnstt://config/" + Convert.ToBase64String(System.Text.Encoding.UTF8.GetBytes(legacy)).Replace('+', '-').Replace('/', '_').TrimEnd('='));
        var legacyProfile = vm.State.Profiles.FirstOrDefault(x => x.Name == "Legacy");
        Assert(legacyProfile != null, "legacy profile imported");
        // lr1 duplicates default Cloudflare (1.1.1.1:53 udp) -> mapped to existing preset; preset-cloudflare-udp also resolves to the mapped one.
        var cf = vm.State.Resolvers.First(r => r.Address == "1.1.1.1:53");
        Assert(legacyProfile!.ResolverIds.All(id => id == cf.Id), "legacy resolver mapped to existing: " + string.Join(",", legacyProfile.ResolverIds));
        // Re-importing the same backup should not grow resolvers (existing address matches).
        await vm.ImportProfilesAsync(legacy);
        Assert(vm.State.Resolvers.Count == beforeCount, "no duplicate resolver entries (lr2 had same address as Google default)");

        // Invalid payloads produce a message, not a crash.
        var messages = new List<string>();
        vm.MessageShown += m => messages.Add(m);
        await vm.ImportProfilesAsync("garbage");
        await vm.ImportProfilesAsync("{\"profiles\":[]}");
        Assert(messages.Any(m => m.StartsWith("Import failed")), "invalid import reported");
        vm.Dispose();
    }

    private static Task TestHotshareConfigAndPresets()
    {
        var state = new AppState
        {
            Resolvers = new List<ResolverEntry> { new() { Id = "r1", Name = "CF", Address = "1.1.1.1:53", Type = "udp" } },
            Profiles = new List<Profile>
            {
                new() { Id = "p1", Name = "Amsterdam", Domain = "t.example.com", PublicKey = new string('a', 64), SshHost = "127.0.0.1" },
            },
            Clones = new List<CloneSpec> { new() { Id = "c1", Name = "amsterdam-1234567890", ProfileId = "p1" } },
        };
        state.Settings.SocksPort = 10808;
        state.Settings.HotshareEnabled = true;
        state.Settings.HotshareAuthMode = "userpass";
        state.Settings.HotshareUsername = "u ser";
        state.Settings.HotsharePassword = "p@ss:w/rd";
        var (ok, json, err) = EngineConfigFactory.Build(state);
        Assert(ok && json != null, "share config built: " + err);
        Assert(json!.Contains("\"share\":{"), "share block present in engine config");
        Assert(json.Contains("\"enabled\":true"), "share enabled serialized");
        Assert(json.Contains("\"socksPort\":10808") && json.Contains("\"httpPort\":10809"), "share ports serialized");
        Assert(json.Contains("\"mode\":\"userpass\""), "share auth mode serialized");
        Assert(json.Contains("\"probeOnConnect\":true"), "probeOnConnect serialized");

        var socksUrl = HotshareService.BuildSocksUrl("192.168.1.20", 10808, true, "u ser", "p@ss:w/rd");
        Assert(socksUrl == "socks5://u%20ser:p%40ss%3Aw%2Frd@192.168.1.20:10808", "socks URL escaping: " + socksUrl);
        Assert(HotshareService.BuildHttpUrl("192.168.1.20", 10809, false, "", "") == "http://192.168.1.20:10809", "http URL without auth");

        state.Settings.HotshareEnabled = false;
        var (_, offJson, _) = EngineConfigFactory.Build(state);
        Assert(offJson!.Contains("\"enabled\":false"), "share disabled serialized");
        Assert(offJson.Contains("\"mode\":\"none\""), "auth mode disabled when Hotshare is off");

        foreach (var p in Options.TransportPresets)
        {
            var s = new AppSettings
            {
                SendBufferKb = p.SendBufferKb,
                RecvBufferKb = p.RecvBufferKb,
                Cipher = p.Cipher,
                TcpNoDelay = p.TcpNoDelay,
                KcpNoDelay = p.KcpNoDelay,
                ConnectTimeoutSec = p.ConnectTimeoutSec,
                DnsPollIntervalMs = p.DnsPollIntervalMs,
                DnsMaxPollIntervalMs = p.DnsMaxPollIntervalMs,
                ProbeOnConnect = p.ProbeOnConnect,
            };
            Assert(Options.MatchTransportPresetWire(s) == p.Wire, "preset matching for " + p.Wire);
        }
        Assert(Options.MatchTransportPresetWire(new AppSettings()) == "balanced", "balanced preset is the default");
        Assert(new AppSettings().Strategy == "adaptive", "adaptive balancing is the default");
        return Task.CompletedTask;
    }

    private static async Task TestEngineLifecycle()
    {
        var (vm, engine, conn, telemetry, logs, proxy) = BuildVm("engine");
        using var _engine = engine;
        try
        {
            // Free ports unlikely to collide.
            vm.Settings.SocksPort = 28088;
            vm.Settings.UdpgwPort = 27300;
            vm.Settings.ManageSystemProxy = false;
            vm.Settings.TrafficMode = "proxy";
            vm.Settings.ConnectTimeoutSec = 5;
            vm.Settings.KeepAliveSeconds = 10;
            vm.Settings.MaxReconnect = 1;

            var p = new Profile { Name = "Dummy", Domain = "t.example.com", PublicKey = new string('0', 64), SshHost = "127.0.0.1", SshUser = "root" };
            await vm.SaveProfileAsync(p);
            await vm.AddClonesAsync(p.Id, 2);
            Assert(!proxy.HasBackup, "no proxy backup yet");
            Assert(!engine.HasEngine, "engine not created before connect");

            var launch = conn.PrepareLaunch(vm.State, m => Console.WriteLine("  notify: " + m));
            Assert(launch != null && launch.Mode == "proxy" && launch.HttpPort == 28089, "launch prepared");

            await conn.StartAsync(launch!);
            Assert(conn.State.Phase == VpnPhase.Connected, "connected state, got " + conn.State.Phase + " " + conn.State.Message);
            Assert(engine.HasEngine, "engine created");
            Assert(!proxy.HasBackup, "system proxy not touched when ManageSystemProxy=false");

            var snap = await engine.SnapshotAsync();
            Assert(snap.Running && snap.Clones.Count == 2 && snap.SocksAddr == "127.0.0.1:28088", "snapshot running with 2 clones");
            Assert(snap.Clones.All(c => c.State is "connecting" or "reconnecting" or "healthy" or "quarantined"), "clones supervised");

            // Reconcile: rename one clone -> 1 kept, 1 restarted.
            var cloneSpec = vm.State.Clones[0];
            cloneSpec.Name = "Dummy renamed";
            var (ok, cfg, _) = EngineConfigFactory.Build(vm.State, requireClones: false);
            Assert(ok && cfg != null, "config built for reconcile");
            var report = await conn.UpdateConfigAsync(cfg!);
            Assert(report != null && report.Running && report.Kept == 1 && report.Restarted == 1 && report.Removed == 0, $"reconcile report {report?.Message}");

            // Telemetry pump picks up snapshot + drained logs.
            telemetry.Start();
            await Task.Delay(1500);
            Assert(telemetry.Current.Engine.Running, "telemetry pump reports running engine");
            Assert(telemetry.Current.TunRunning && telemetry.Current.TunTxBytes == telemetry.Current.Engine.TotalTxBytes, "telemetry aliases tunnel counters");
            var collected = logs.Snapshot();
            Assert(collected.Any(l => l.Scope == "engine" && l.Msg.Contains("reconcile")), "reconcile log drained into LogStore");
            Assert(collected.Any(l => l.Scope == "vpn"), "vpn logs present");

            // Diagnostics through the live engine (dummy server -> no clone completes; must not throw).
            var ping = await conn.PingAsync(new PingRequest { Target = "1.1.1.1:443", TimeoutMs = 1200, IncludeResolvers = false });
            Assert(ping != null && ping.Clones.Count == 2, "ping report returned with 2 clone rows");

            // Reset stats keeps the engine running.
            await conn.ResetStatsAsync();
            Assert((await engine.SnapshotAsync()).Running, "still running after resetStats");

            // Network change nudge.
            await conn.NotifyNetworkChangeAsync();

            await conn.StopAsync();
            Assert(conn.State.Phase == VpnPhase.Disconnected, "disconnected after stop");
            Assert(!engine.HasEngine, "engine closed after stop");
        }
        finally
        {
            telemetry.Dispose();
            vm.Dispose();
        }
        await Task.CompletedTask;
    }

    private static async Task TestSystemProxyRegistry()
    {
        // Opt-in test: touches the current user's WinINET proxy values and restores them.
        var logs = new LogStore();
        var backupPath = Path.Combine(Path.GetTempPath(), "multdnstt-tests", "proxy-backup-" + Guid.NewGuid().ToString("N") + ".json");
        Directory.CreateDirectory(Path.GetDirectoryName(backupPath)!);
        var svc = new SystemProxyService(backupPath);
        var before = svc.Current();
        try
        {
            Assert(svc.Apply(28089, logs), "apply returned true");
            var applied = svc.Current();
            Assert(applied.Enabled && applied.Server == "127.0.0.1:28089", $"proxy now points to bridge ({applied.Enabled}, {applied.Server})");
            Assert(svc.HasBackup, "backup written");
            Assert(svc.ReadBackup()!.AppliedPort == 28089, "backup records applied port");
        }
        finally
        {
            Assert(svc.Restore(logs), "restore returned true");
        }
        var after = svc.Current();
        Assert(after.Enabled == before.Enabled && after.Server == before.Server, $"proxy restored ({before.Enabled}/{before.Server} -> {after.Enabled}/{after.Server})");
        Assert(!svc.HasBackup, "backup removed after restore");
        await Task.CompletedTask;
    }
}
