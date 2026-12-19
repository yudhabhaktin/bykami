using System.IO;
using System.Net.Http;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.Json;
using System.Windows.Threading;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Core.Protocol;
using Bykami.Booth.Imaging;

namespace Bykami.Booth.App;

internal sealed record ConfigRefreshOutcome(
    bool Ok,
    ConfigRefreshStatus? Status,
    int? Version,
    bool Applied,
    string? Error);

/// <summary>
/// App-side integration with the Supervisor pipe, the cloud config fetch and
/// the remote commands. UI mutation is always dispatched onto the UI thread;
/// no secret (token, PIN, enrollment code) is ever logged.
/// </summary>
internal sealed class BoothBridge : IAsyncDisposable
{
    private readonly string root;
    private readonly SimFlow flow;
    private readonly Dispatcher dispatcher;
    private readonly Uri apiBaseUrl;
    private readonly HttpClient http;
    private readonly BoothApiClient api;
    private readonly BoothConfigService configService;
    private readonly FrameSyncService frameSync;
    private readonly OutboxWorker outbox;
    private readonly SupervisorClient supervisor;
    private readonly BoothStatusComposer composer = new();
    private readonly CancellationTokenSource stop = new();
    private readonly SemaphoreSlim refreshSignal = new(0, 1);
    private readonly SemaphoreSlim refreshGate = new(1, 1);
    private readonly SemaphoreSlim applyGate = new(1, 1);
    private readonly SemaphoreSlim commandGate = new(1, 1);
    private readonly SemaphoreSlim templateGate = new(1, 1);
    private readonly object enrollGate = new();
    private readonly List<Task> commandTasks = [];
    private BoothCredential? credential;
    private TaskCompletionSource<EnrollResultMessage>? pendingEnroll;
    private UpdateStatusMessage? updateStatus;
    private string? lastDoctor;
    private string? lastCommandDetail;
    private string? enrolledOutletName;
    private string lastApiResult = "belum dicek";
    private Task? loop;
    private Task? syncLoop;
    private Task? outboxLoop;
    private int disposed;

    public BoothBridge(string root, SimFlow flow, Dispatcher dispatcher, string? pipeName = null)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(root);
        this.root = Path.GetFullPath(root);
        this.flow = flow ?? throw new ArgumentNullException(nameof(flow));
        this.dispatcher = dispatcher ?? throw new ArgumentNullException(nameof(dispatcher));
        apiBaseUrl = ParseBaseUrl(flow.Settings.ApiBaseUrl);
        if (!string.IsNullOrWhiteSpace(flow.Settings.ApiBaseUrl) && !IsValidBaseUrl(flow.Settings.ApiBaseUrl))
            AppLog.Write(this.root, "api_base_url tidak valid; memakai API default");
        http = new HttpClient(new SocketsHttpHandler { PooledConnectionLifetime = TimeSpan.FromMinutes(5) })
        {
            Timeout = TimeSpan.FromSeconds(30)
        };
        api = new BoothApiClient(http, new BoothApiOptions
        {
            BaseUrl = apiBaseUrl,
            Version = AppInfo.Version,
            Component = BoothComponent.App,
            TokenProvider = () => Credential?.Token
        });
        configService = new BoothConfigService(api, flow.Db);
        frameSync = new FrameSyncService(
            api,
            flow.DataRoot,
            flow.ConfigRoot,
            () => Credential,
            builtinTemplates: Template.BuiltinEntries,
            log: message => AppLog.Write(this.root, "framesync: " + message));
        outbox = new OutboxWorker(api, flow.Db, flow.DataRoot,
            message => AppLog.Write(this.root, "outbox: " + message),
            enabled: () => Credential is not null);
        supervisor = new SupervisorClient(pipeName ?? SupervisorClient.DefaultPipeName, AppInfo.Version, Environment.ProcessId);
        supervisor.MessageReceived += OnPipeMessage;
        supervisor.ConnectionChanged += OnConnectionChanged;
        frameSync.SyncCompleted += OnFrameSyncCompleted;
    }

    public event Action? ConnectionChanged;
    public event Action? ConfigApplied;
    public event Action? UpdateChanged;
    public event Action? DoctorChanged;
    public event Action? StateChanged;
    public event Action? ExitRequested;
    public event Action<bool>? RestartRequested;

    public string ApiBaseUrl => apiBaseUrl.AbsoluteUri.TrimEnd('/');
    public string Root => root;
    public bool SupervisorConnected => supervisor.Connected;
    public BoothCredential? Credential => Volatile.Read(ref credential);
    public bool Enrolled => Credential is not null;
    public int AppliedVersion => configService.AppliedVersion ?? 0;
    public int? PendingVersion => configService.PendingVersion;
    public bool HasPendingApply => configService.PendingVersion is not null;
    public string? LastDoctorText => Volatile.Read(ref lastDoctor);
    public string? LastCommandDetail => Volatile.Read(ref lastCommandDetail);
    public string? EnrolledOutletName => Volatile.Read(ref enrolledOutletName);
    public string LastApiResult => Volatile.Read(ref lastApiResult);
    public FrameSyncResult? FrameSync => frameSync.LastResult;
    public string? FrameSyncText
    {
        get
        {
            var result = frameSync.LastResult;
            if (result is null) return null;
            if (result.Skipped) return "Frame · belum terdaftar";
            string when = result.At.ToLocalTime().ToString("HH:mm", System.Globalization.CultureInfo.InvariantCulture);
            if (!result.Ok)
                return $"Frame · gagal {when}" +
                    (string.IsNullOrWhiteSpace(result.Error) ? "" : " · " + Compact(result.Error, 80));
            string report = result.ReportOk
                ? result.Uploaded > 0 ? $", {result.Uploaded} artwork" : ""
                : ", laporan gagal";
            return $"Frame · ok {when} · {(result.Changed ? "diperbarui" : "terbaru")}{report}";
        }
    }
    public UpdateStatusMessage? UpdateStatus => Volatile.Read(ref updateStatus);
    public string? UpdateStatusText => FormatUpdateStatus(UpdateStatus);
    public BoothConfig? AppliedConfig => configService.AppliedConfig;

    public async Task InitializeAsync(CancellationToken ct = default)
    {
        var loaded = CredentialFile.Load(root);
        Volatile.Write(ref credential, loaded);
        AppLog.Write(root, loaded is null ? "credential tidak ada atau tidak valid" : "credential dimuat");
        if (configService.AppliedConfig is { } applied)
        {
            await OnUiAsync(() => flow.ApplyConfigAsync(applied, ct));
        }
    }

    public void Start()
    {
        if (loop is not null) return;
        supervisor.Start();
        loop = Task.Run(() => ConfigLoopAsync(stop.Token));
        syncLoop = Task.Run(() => FrameSyncLoopAsync(stop.Token));
        outboxLoop = Task.Run(() => outbox.RunAsync(stop.Token));
        outbox.Signal();
        SignalRefresh();
    }

    public void SignalOutbox() => outbox.Signal();

    /// <summary>
    /// Creates (or reuses, server-side idempotently) the gallery for a session
    /// and returns only its public URL for the QR. The gallery token and URL
    /// are never logged or persisted locally.
    /// </summary>
    public async Task<string?> CreateGalleryForDeliveryAsync(string sessionId, CancellationToken ct = default)
    {
        if (Credential is null || string.IsNullOrWhiteSpace(sessionId)) return null;
        try
        {
            var gallery = await api.CreateGalleryAsync(sessionId, ct).ConfigureAwait(false);
            SetApiResult("gallery ok");
            AppLog.Write(root, "gallery siap");
            return gallery.Url;
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            return null;
        }
        catch (Exception error) when (error is BoothApiException or BoothApiTransportException
            or BoothApiProtocolException or InvalidOperationException or HttpRequestException
            or IOException or OperationCanceledException)
        {
            AppLog.Write(root, "gallery gagal: " + SafeError(error));
            return null;
        }
    }

    /// <summary>
    /// Sends the optional WhatsApp delivery request. The phone number is passed
    /// through to the API only; it is never logged here or attached to errors.
    /// </summary>
    public async Task<DeliverySubmitResult> RequestDeliveryAsync(string sessionId, string phone,
        string consentVersion, CancellationToken ct = default)
    {
        if (Credential is null)
            return new DeliverySubmitResult(false, DeliveryMessages.Inactive);
        if (string.IsNullOrWhiteSpace(phone))
            return new DeliverySubmitResult(false, DeliveryMessages.InvalidPhone);
        try
        {
            await api.RequestDeliveryAsync(sessionId, phone, consentVersion, ct).ConfigureAwait(false);
            AppLog.Write(root, "delivery request ok");
            return new DeliverySubmitResult(true, DeliveryMessages.Success);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            return new DeliverySubmitResult(false, DeliveryMessages.Generic);
        }
        catch (Exception error) when (error is BoothApiException or BoothApiTransportException
            or BoothApiProtocolException or InvalidOperationException or HttpRequestException
            or IOException or OperationCanceledException or ArgumentException)
        {
            string message = DeliveryMessages.Describe(error);
            AppLog.Write(root, "delivery gagal: " + SafeError(error));
            return new DeliverySubmitResult(false, message);
        }
    }

    private static string SafeError(Exception error) => error switch
    {
        BoothApiException api => $"HTTP {(int)api.StatusCode}",
        BoothApiTransportException transport => transport.TimedOut ? "timeout" : "transport",
        BoothApiProtocolException => "invalid response",
        InvalidOperationException => "not enrolled",
        OperationCanceledException => "timeout",
        HttpRequestException => "transport",
        IOException => "io",
        _ => error.GetType().Name
    };

    private async Task FrameSyncLoopAsync(CancellationToken ct)
    {
        try { await frameSync.RunAsync(ct).ConfigureAwait(false); }
        catch (OperationCanceledException) { }
        catch (Exception error)
        {
            AppLog.Write(root, "frame sync loop error: " + error.GetType().Name);
        }
    }

    private void OnFrameSyncCompleted(FrameSyncResult result)
    {
        if (result.Changed) _ = SafeReloadTemplatesAsync();
        Notify(() => StateChanged?.Invoke());
    }

    private async Task SafeReloadTemplatesAsync()
    {
        try { await ReloadTemplatesAsync().ConfigureAwait(false); }
        catch (OperationCanceledException) { }
        catch (Exception error)
        {
            AppLog.Write(root, "reload templates gagal: " + error.GetType().Name);
        }
    }

    private async Task ReloadTemplatesAsync()
    {
        await templateGate.WaitAsync(stop.Token).ConfigureAwait(false);
        try
        {
            await OnUiAsync(() =>
            {
                flow.ReloadTemplates();
                return true;
            }).ConfigureAwait(false);
        }
        finally
        {
            templateGate.Release();
        }
    }

    public StatusMessage ComposeStatus(StatusSnapshot snapshot) => composer.Compose(snapshot);

    public async Task<bool> SendStatusAsync(StatusMessage status, CancellationToken ct = default)
    {
        try { return await supervisor.SendAsync(status, ct); }
        catch (OperationCanceledException) { return false; }
        catch (Exception) { return false; }
    }

    public async Task<EnrollResultMessage> EnrollAsync(string? input, CancellationToken ct = default)
    {
        if (!EnrollmentCode.TryNormalize(input, out string code))
            return new EnrollResultMessage { Ok = false, Error = "Kode harus 8 karakter A-Z dan 2-7." };
        if (!supervisor.Connected)
            return new EnrollResultMessage { Ok = false, Error = "Supervisor terputus - pendaftaran butuh Supervisor terhubung." };
        var completion = new TaskCompletionSource<EnrollResultMessage>(TaskCreationOptions.RunContinuationsAsynchronously);
        lock (enrollGate)
        {
            if (pendingEnroll is not null)
                return new EnrollResultMessage { Ok = false, Error = "Pendaftaran sedang berjalan." };
            pendingEnroll = completion;
        }
        try
        {
            bool sent;
            try { sent = await supervisor.SendAsync(new EnrollMessage { Code = code }, ct); }
            catch (OperationCanceledException)
            {
                return new EnrollResultMessage { Ok = false, Error = "Pendaftaran dibatalkan." };
            }
            if (!sent) return new EnrollResultMessage { Ok = false, Error = "Gagal mengirim kode ke Supervisor." };
            EnrollResultMessage result;
            try
            {
                result = await completion.Task.WaitAsync(TimeSpan.FromSeconds(30), ct);
            }
            catch (TimeoutException)
            {
                return new EnrollResultMessage { Ok = false, Error = "Supervisor tidak menjawab." };
            }
            catch (IOException error)
            {
                return new EnrollResultMessage { Ok = false, Error = error.Message };
            }
            catch (OperationCanceledException)
            {
                return new EnrollResultMessage { Ok = false, Error = "Pendaftaran dibatalkan." };
            }

            if (!result.Ok)
            {
                AppLog.Write(root, "enroll gagal: " + Compact(result.Error ?? "error", 160));
                return result;
            }
            var loaded = CredentialFile.Load(root);
            if (loaded is null)
            {
                AppLog.Write(root, "enroll ok tetapi kredensial gagal dibaca");
                return new EnrollResultMessage { Ok = false, Error = "Kredensial tersimpan tetapi gagal dibaca aplikasi." };
            }
            Volatile.Write(ref credential, loaded);
            if (result.Outlet is { } outlet && !string.IsNullOrWhiteSpace(outlet.Name))
                Volatile.Write(ref enrolledOutletName, outlet.Name);
            AppLog.Write(root, "enroll ok");
            flow.Audit("enroll");
            SignalRefresh();
            Notify(() => StateChanged?.Invoke());
            return result;
        }
        finally
        {
            lock (enrollGate)
            {
                if (ReferenceEquals(pendingEnroll, completion)) pendingEnroll = null;
            }
        }
    }

    public async Task<ConfigRefreshOutcome> RefreshConfigAsync(CancellationToken ct = default)
    {
        await refreshGate.WaitAsync(ct);
        try
        {
            if (Credential is null)
            {
                SetApiResult("belum terdaftar");
                return new ConfigRefreshOutcome(false, null, null, false, "belum terdaftar");
            }
            try
            {
                var result = await configService.RefreshAsync(ct);
                string summary = result.Status switch
                {
                    ConfigRefreshStatus.NotModified when result.Version is int notModified => $"ok 304 v{notModified}",
                    ConfigRefreshStatus.Pending when result.Version is int pending => $"ok v{pending}",
                    ConfigRefreshStatus.Ignored when result.Version is int ignored => $"ok diabaikan v{ignored}",
                    _ => "ok"
                };
                SetApiResult(summary);
                AppLog.Write(root, "config " + summary);
                bool applied = false;
                if (configService.PendingVersion is not null)
                    applied = await TryApplyPendingAsync(ct);
                return new ConfigRefreshOutcome(true, result.Status,
                    result.Version ?? configService.AppliedVersion, applied, null);
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception error) when (error is BoothApiException or BoothApiTransportException
                or BoothApiProtocolException or BoothConfigException or InvalidOperationException
                or HttpRequestException or TaskCanceledException or IOException or OperationCanceledException)
            {
                string message = Compact(DescribeApiError(error), 200);
                SetApiResult("gagal: " + message);
                AppLog.Write(root, $"config gagal: {error.GetType().Name}: {message}");
                return new ConfigRefreshOutcome(false, null, null, false, message);
            }
        }
        finally
        {
            refreshGate.Release();
        }
    }

    public async Task<bool> TryApplyPendingAsync(CancellationToken ct = default)
    {
        await applyGate.WaitAsync(ct);
        try
        {
            if (!HasPendingApply) return false;
            BoothConfig? applied = null;
            await OnUiAsync(async () =>
            {
                if (!flow.IsIdleForConfig) return;
                if (configService.PendingVersion is not int version) return;
                var config = configService.ApplyPending(version);
                await flow.ApplyConfigAsync(config, ct);
                flow.Audit($"config v{config.Version} applied");
                applied = config;
            });
            if (applied is null) return false;
            AppLog.Write(root, $"config v{applied.Version} applied");
            Notify(() => ConfigApplied?.Invoke());
            return true;
        }
        finally
        {
            applyGate.Release();
        }
    }

    public Task<string> RunDoctorAsync() => RunDoctorCoreAsync(notify: true);

    private async Task<string> RunDoctorCoreAsync(bool notify)
    {
        string text = await OnUiAsync(() =>
        {
            var status = flow.CreateStatusSnapshot(DateTimeOffset.UtcNow);
            var camera = status.Devices.First(device => device.Role == DeviceRole.Camera);
            var printer = status.Devices.First(device => device.Role == DeviceRole.Printer);
            string cameraText = $"{camera.Driver} {HealthName(camera.Health)}" + (camera.Code is null ? "" : $"({camera.Code})");
            string printerText = $"{printer.Driver} {HealthName(printer.Health)}" + (printer.Code is null ? "" : $"({printer.Code})");
            string queues = string.IsNullOrWhiteSpace(flow.Inventory) ? "tidak ada" : flow.Inventory.Replace("\n", " | ");
            long disk = DiskFreeGb(flow.DataRoot);
            string db = flow.Db.IntegrityCheck();
            string config = flow.Dev
                ? "dev (builtin)"
                : $"v{AppliedVersion}" +
                  (configService.PendingVersion is int pending ? $" (pending v{pending})" : "") +
                  (configService.AppliedConfig is null ? " belum ada snapshot" : " snapshot ok");
            string credentialText = Enrolled ? "ada" : "tidak ada";
            string supervisorText = SupervisorConnected ? "terhubung" : "terputus";
            return $"Kamera {cameraText} · Printer {printerText} · Antrean {queues} · Mode {(flow.Dev ? "sim" : "nyata")} · " +
                $"Disk {disk} GB · DB {db} · Config {config} · API {LastApiResult} · " +
                $"Kredensial {credentialText} · Supervisor {supervisorText} · {FrameSyncText ?? "Frame · belum dicek"}";
        });
        Volatile.Write(ref lastDoctor, text);
        if (notify) Notify(() => { DoctorChanged?.Invoke(); StateChanged?.Invoke(); });
        return text;
    }

    public static string? FormatUpdateStatus(UpdateStatusMessage? status)
    {
        if (status is null) return null;
        string target = string.IsNullOrWhiteSpace(status.Target)
            ? ""
            : "v" + status.Target.Trim().TrimStart('v', 'V');
        return status.State switch
        {
            "available" => string.IsNullOrEmpty(target) ? "Pembaruan tersedia" : $"Pembaruan tersedia: {target}",
            "idle" => "Pembaruan: tidak ada",
            "downloading" => string.IsNullOrEmpty(target) ? "Mengunduh pembaruan…" : $"Mengunduh pembaruan {target}…",
            "verifying" => string.IsNullOrEmpty(target) ? "Memverifikasi pembaruan…" : $"Memverifikasi pembaruan {target}…",
            "staging" => string.IsNullOrEmpty(target) ? "Menyiapkan pembaruan…" : $"Menyiapkan pembaruan {target}…",
            "failed" or "error" => string.IsNullOrEmpty(target) ? "Pembaruan gagal" : $"Pembaruan gagal {target}",
            _ => string.IsNullOrEmpty(target) ? $"Pembaruan: {status.State}" : $"Pembaruan: {status.State} {target}"
        };
    }

    private async Task ConfigLoopAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            try
            {
                await refreshSignal.WaitAsync(TimeSpan.FromMinutes(5), ct);
            }
            catch (OperationCanceledException)
            {
                break;
            }
            if (ct.IsCancellationRequested) break;
            if (Credential is null) continue;
            try
            {
                await RefreshConfigAsync(ct);
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                break;
            }
            catch (Exception error)
            {
                AppLog.Write(root, "config loop error: " + error.GetType().Name);
            }
        }
    }

    private void SignalRefresh()
    {
        try { refreshSignal.Release(); }
        catch (SemaphoreFullException) { }
        catch (ObjectDisposedException) { }
    }

    private void OnConnectionChanged(bool connected)
    {
        if (connected)
        {
            composer.ResetInventory();
            AppLog.Write(root, "supervisor terhubung");
        }
        else
        {
            AppLog.Write(root, "supervisor terputus");
            TaskCompletionSource<EnrollResultMessage>? pending;
            lock (enrollGate) pending = pendingEnroll;
            pending?.TrySetException(new IOException("Supervisor terputus."));
        }
        Notify(() =>
        {
            ConnectionChanged?.Invoke();
            StateChanged?.Invoke();
        });
    }

    private void OnPipeMessage(PipeMessage message)
    {
        switch (message)
        {
            case EnrollResultMessage result:
                TaskCompletionSource<EnrollResultMessage>? pending;
                lock (enrollGate) pending = pendingEnroll;
                pending?.TrySetResult(result);
                break;
            case ConfigAvailableMessage available:
                AppLog.Write(root, $"config_available v{available.Version}");
                SignalRefresh();
                break;
            case UpdateStatusMessage update:
                Volatile.Write(ref updateStatus, update);
                AppLog.Write(root, $"update_status {update.State}" + (update.Target is null ? "" : $" {update.Target}"));
                Notify(() =>
                {
                    UpdateChanged?.Invoke();
                    StateChanged?.Invoke();
                });
                break;
            case CommandMessage command:
                StartCommand(command);
                break;
            case ExitMessage exit:
                AppLog.Write(root, $"exit {exit.Reason}");
                Notify(() => ExitRequested?.Invoke());
                break;
        }
    }

    private void StartCommand(CommandMessage command)
    {
        Task task = Task.Run(() => HandleCommandAsync(command));
        lock (commandTasks) commandTasks.Add(task);
        _ = task.ContinueWith(completed =>
        {
            lock (commandTasks) commandTasks.Remove(completed);
        }, TaskScheduler.Default);
    }

    private async Task HandleCommandAsync(CommandMessage command)
    {
        try
        {
            await commandGate.WaitAsync(stop.Token);
        }
        catch (OperationCanceledException)
        {
            return;
        }
        AckMessage? ack = null;
        Action? afterAck = null;
        try
        {
            if (!flow.Db.TryBeginCommand(command.Id, DateTimeOffset.UtcNow))
            {
                AppLog.Write(root, $"command {command.Id} sudah pernah diterima");
                return;
            }
            CommandDecision decision = CommandPolicy.Classify(command.Kind);
            switch (decision.Action)
            {
                case CommandAction.ReloadConfig:
                    ack = await HandleReloadConfigAsync(command.Id);
                    break;
                case CommandAction.Doctor:
                {
                    string text = await RunDoctorCoreAsync(notify: true);
                    ack = CommandPolicy.Ack(command.Id, AckStatus.Done, Compact(text, 1000));
                    break;
                }
                case CommandAction.CollectDiagnostics:
                    ack = await HandleDiagnosticsAsync(command.Id);
                    break;
                case CommandAction.ClearCache:
                {
                    int removed = SyncedFramesCache.Clear(flow.DataRoot);
                    await ReloadTemplatesAsync();
                    ack = CommandPolicy.Ack(command.Id, AckStatus.Done,
                        removed == 0 ? "tidak ada cache frame" : $"{removed} berkas cache frame dihapus");
                    break;
                }
                case CommandAction.RestartApp:
                {
                    bool force = ReadForce(command.Args);
                    bool deferred = !force && !flow.IsIdleForExit;
                    ack = CommandPolicy.Ack(command.Id, AckStatus.Done,
                        deferred ? "mulai ulang ditunda sampai sesi selesai" : "mulai ulang aplikasi");
                    afterAck = () => Notify(() => RestartRequested?.Invoke(force));
                    break;
                }
                case CommandAction.ResyncFrames:
                    ack = await HandleResyncFramesAsync(command.Id);
                    break;
                default:
                    ack = CommandPolicy.Ack(command.Id, decision.ImmediateStatus ?? AckStatus.Rejected,
                        decision.Detail ?? "");
                    break;
            }
        }
        catch (Exception error)
        {
            AppLog.Write(root, $"command {command.Id} gagal: {error.GetType().Name}: {Compact(error.Message, 160)}");
            ack ??= CommandPolicy.Ack(command.Id, AckStatus.Failed,
                "perintah gagal: " + Compact(error.Message, 160));
        }
        finally
        {
            commandGate.Release();
        }
        if (ack is null) return;
        try
        {
            flow.Db.FinishCommand(command.Id, CommandPolicy.StatusText(ack.Status), DateTimeOffset.UtcNow);
        }
        catch (Exception error)
        {
            AppLog.Write(root, "commands_seen gagal: " + error.GetType().Name);
        }
        await TrySendAckAsync(ack);
        Volatile.Write(ref lastCommandDetail, ack.Detail);
        AppLog.Write(root,
            $"command {command.Id} {command.Kind} -> {CommandPolicy.StatusText(ack.Status)}: {Compact(ack.Detail, 180)}");
        afterAck?.Invoke();
    }

    private async Task<AckMessage> HandleReloadConfigAsync(string commandId)
    {
        ConfigRefreshOutcome outcome = await RefreshConfigAsync(stop.Token);
        if (!outcome.Ok)
            return CommandPolicy.Ack(commandId, AckStatus.Failed,
                "gagal memuat config: " + Compact(outcome.Error ?? "tidak diketahui", 160));
        if (outcome.Applied)
            return CommandPolicy.Ack(commandId, AckStatus.Done, $"config v{outcome.Version} diterapkan");
        if (configService.PendingVersion is int pending)
            return CommandPolicy.Ack(commandId, AckStatus.Done, $"config v{pending} menunggu idle");
        if (outcome.Status == ConfigRefreshStatus.NotModified)
            return CommandPolicy.Ack(commandId, AckStatus.Done, $"config v{configService.AppliedVersion ?? 0} terbaru");
        return CommandPolicy.Ack(commandId, AckStatus.Done, $"config v{configService.AppliedVersion ?? outcome.Version ?? 0} tetap");
    }

    private async Task<AckMessage> HandleResyncFramesAsync(string commandId)
    {
        if (Credential is null)
            return CommandPolicy.Ack(commandId, AckStatus.Failed, "belum terdaftar");
        var result = await frameSync.SyncAsync(stop.Token);
        await ReloadTemplatesAsync();
        Notify(() => StateChanged?.Invoke());
        if (result.Skipped)
            return CommandPolicy.Ack(commandId, AckStatus.Failed, "belum terdaftar");
        if (!result.Ok)
            return CommandPolicy.Ack(commandId, AckStatus.Failed,
                "sinkronisasi frame gagal: " + Compact(result.Error ?? "tidak diketahui", 160));
        string detail = result.Changed ? "katalog frame diperbarui" : "frame terbaru";
        if (!result.ReportOk)
            detail += "; laporan gagal: " + Compact(result.ReportError ?? "tidak diketahui", 100);
        else if (result.Uploaded > 0)
            detail += $"; {result.Uploaded} artwork diunggah";
        return CommandPolicy.Ack(commandId, AckStatus.Done, detail);
    }

    private async Task<AckMessage> HandleDiagnosticsAsync(string commandId)
    {
        var cred = Credential;
        if (cred is null)
            return CommandPolicy.Ack(commandId, AckStatus.Failed, "belum terdaftar");
        byte[] bundle;
        try
        {
            var input = await BuildDiagnosticsInputAsync(cred);
            bundle = DiagnosticsBundle.Build(input);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or InvalidDataException
            or JsonException or NotSupportedException or ArgumentException)
        {
            AppLog.Write(root, "diagnostik build gagal: " + error.GetType().Name);
            return CommandPolicy.Ack(commandId, AckStatus.Failed,
                "gagal membuat bundel diagnostik: " + Compact(error.Message, 120));
        }
        try
        {
            await api.PostDiagnosticsAsync(commandId, bundle, stop.Token);
            SetApiResult("ok (diagnostik)");
            AppLog.Write(root, $"diagnostik terunggah ({bundle.Length} B)");
            return CommandPolicy.Ack(commandId, AckStatus.Done, $"diagnostik terunggah ({bundle.Length} B)");
        }
        catch (OperationCanceledException) when (stop.IsCancellationRequested)
        {
            return CommandPolicy.Ack(commandId, AckStatus.Failed, "diagnostik dibatalkan");
        }
        catch (Exception error) when (error is BoothApiException or BoothApiTransportException
            or BoothApiProtocolException or InvalidOperationException or HttpRequestException
            or OperationCanceledException or IOException)
        {
            string message = Compact(DescribeApiError(error), 120);
            SetApiResult("gagal: diagnostik " + message);
            AppLog.Write(root, $"diagnostik upload gagal: {error.GetType().Name}: {message}");
            return CommandPolicy.Ack(commandId, AckStatus.Failed, "gagal mengunggah diagnostik: " + message);
        }
    }

    private async Task<DiagnosticsInput> BuildDiagnosticsInputAsync(BoothCredential credential)
    {
        string doctor = await RunDoctorCoreAsync(notify: true);
        var logs = ReadLogs();
        var counts = flow.Db.DiagnosticsCounts();
        return await OnUiAsync(() => new DiagnosticsInput(
            DateTimeOffset.UtcNow,
            AppInfo.Version,
            Environment.OSVersion.VersionString,
            RuntimeInformation.FrameworkDescription,
            TimeZoneInfo.Local.Id,
            SupervisorConnected,
            Enrolled,
            credential.BoothId,
            credential.Outlet.Code,
            ApiBaseUrl,
            AppliedVersion,
            configService.PendingVersion,
            doctor,
            flow.Settings,
            configService.AppliedConfig,
            counts,
            flow.InventoryJson,
            logs,
            credential.Token));
    }

    private List<DiagnosticsLog> ReadLogs()
    {
        var logs = new List<DiagnosticsLog>();
        string logsDirectory = Path.Combine(root, "logs");
        if (Directory.Exists(logsDirectory))
        {
            try
            {
                var files = Directory.EnumerateFiles(logsDirectory, "*.log")
                    .OrderByDescending(File.GetLastWriteTimeUtc)
                    .Take(8)
                    .OrderBy(path => Path.GetFileName(path), StringComparer.Ordinal)
                    .ToArray();
                foreach (string file in files)
                    logs.Add(new DiagnosticsLog(Path.GetFileName(file), ReadTail(file, 256 * 1024)));
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
            }
        }
        string operatorLog = Path.Combine(root, "operator.log");
        if (File.Exists(operatorLog))
        {
            try { logs.Add(new DiagnosticsLog("operator.log", ReadTail(operatorLog, 128 * 1024))); }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
            }
        }
        return logs;
    }

    private static string ReadTail(string path, int maxBytes)
    {
        using var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete);
        if (stream.Length > maxBytes) stream.Seek(-maxBytes, SeekOrigin.End);
        using var reader = new StreamReader(stream, Encoding.UTF8, detectEncodingFromByteOrderMarks: true, 4096, leaveOpen: true);
        return reader.ReadToEnd();
    }

    private async Task TrySendAckAsync(AckMessage ack)
    {
        try { await supervisor.SendAsync(ack, stop.Token); }
        catch (OperationCanceledException) { }
        catch (Exception) { }
    }

    private void SetApiResult(string value) => Volatile.Write(ref lastApiResult, Compact(value, 240));

    private static bool ReadForce(JsonElement args) =>
        args.ValueKind == JsonValueKind.Object &&
        args.TryGetProperty("force", out var force) &&
        force.ValueKind == JsonValueKind.True;

    private static string DescribeApiError(Exception error) => error switch
    {
        BoothApiException api => api.Error,
        BoothApiTransportException transport => transport.TimedOut ? "timeout" : transport.Message,
        BoothApiProtocolException protocol => protocol.Message,
        BoothConfigException config => config.Message,
        OperationCanceledException => "timeout",
        _ => error.Message
    };

    private static string HealthName(HealthState state) => state switch
    {
        HealthState.Ok => "ok",
        HealthState.Degraded => "degraded",
        HealthState.Faulted => "faulted",
        HealthState.Missing => "missing",
        HealthState.Disabled => "disabled",
        _ => state.ToString().ToLowerInvariant()
    };

    private static long DiskFreeGb(string root)
    {
        try
        {
            string? driveRoot = Path.GetPathRoot(Path.GetFullPath(root));
            if (string.IsNullOrEmpty(driveRoot)) return 0;
            return new DriveInfo(driveRoot).AvailableFreeSpace / (1024L * 1024 * 1024);
        }
        catch (Exception error) when (error is IOException or ArgumentException or UnauthorizedAccessException)
        {
            return 0;
        }
    }

    private static string Compact(string? text, int max)
    {
        if (string.IsNullOrWhiteSpace(text)) return "";
        string single = text.Replace('\r', ' ').Replace('\n', ' ').Trim();
        return single.Length <= max ? single : single[..max];
    }

    private static Uri ParseBaseUrl(string? value)
    {
        return TryParseBaseUrl(value, out var parsed) ? parsed : new Uri(BoothApiOptions.DefaultBaseUrl);
    }

    private static bool IsValidBaseUrl(string? value) => TryParseBaseUrl(value, out _);

    private static bool TryParseBaseUrl(string? value, out Uri parsed)
    {
        parsed = new Uri(BoothApiOptions.DefaultBaseUrl);
        if (string.IsNullOrWhiteSpace(value)) return false;
        if (!Uri.TryCreate(value.Trim(), UriKind.Absolute, out var uri) ||
            uri.Scheme is not ("http" or "https") ||
            !string.IsNullOrEmpty(uri.Query) ||
            !string.IsNullOrEmpty(uri.Fragment))
            return false;
        parsed = uri;
        return true;
    }

    private void Notify(Action action)
    {
        if (dispatcher.HasShutdownStarted || dispatcher.HasShutdownFinished) return;
        try
        {
            if (dispatcher.CheckAccess()) action();
            else dispatcher.BeginInvoke(action);
        }
        catch (Exception error) when (error is InvalidOperationException or TaskCanceledException)
        {
        }
    }

    private Task OnUiAsync(Func<Task> action)
    {
        if (dispatcher.CheckAccess()) return action();
        var completion = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        try
        {
            dispatcher.BeginInvoke(new Action(async () =>
            {
                try
                {
                    await action();
                    completion.TrySetResult();
                }
                catch (Exception error)
                {
                    completion.TrySetException(error);
                }
            }));
        }
        catch (Exception error) when (error is InvalidOperationException or TaskCanceledException)
        {
            completion.TrySetException(error);
        }
        return completion.Task;
    }

    private Task<T> OnUiAsync<T>(Func<T> action)
    {
        if (dispatcher.CheckAccess()) return Task.FromResult(action());
        var completion = new TaskCompletionSource<T>(TaskCreationOptions.RunContinuationsAsynchronously);
        try
        {
            dispatcher.BeginInvoke(new Action(() =>
            {
                try { completion.TrySetResult(action()); }
                catch (Exception error) { completion.TrySetException(error); }
            }));
        }
        catch (Exception error) when (error is InvalidOperationException or TaskCanceledException)
        {
            completion.TrySetException(error);
        }
        return completion.Task;
    }

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref disposed, 1) == 1) return;
        stop.Cancel();
        frameSync.SyncCompleted -= OnFrameSyncCompleted;
        await supervisor.DisposeAsync();
        if (loop is not null)
        {
            try { await loop.ConfigureAwait(false); }
            catch (OperationCanceledException) { }
        }
        if (syncLoop is not null)
        {
            try { await syncLoop.ConfigureAwait(false); }
            catch (OperationCanceledException) { }
        }
        if (outboxLoop is not null)
        {
            try { await outboxLoop.ConfigureAwait(false); }
            catch (OperationCanceledException) { }
        }
        Task[] pending;
        lock (commandTasks) pending = commandTasks.ToArray();
        if (pending.Length > 0)
        {
            try { await Task.WhenAll(pending).WaitAsync(TimeSpan.FromSeconds(2)); }
            catch (Exception) { }
        }
        http.Dispose();
    }
}
