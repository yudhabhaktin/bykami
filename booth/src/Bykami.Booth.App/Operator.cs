using Bykami.Booth.Core.Devices;
using System.IO;
using System.Windows.Automation;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Threading;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Devices.Sim;

namespace Bykami.Booth.App;

public partial class BoothWindow
{
    Kiosk? customer;
    Access role;
    long activity;
    bool enrolling;
    public bool Restart { get; private set; }

    partial void SetupOperator()
    {
        var hold = new DispatcherTimer { Interval = TimeSpan.FromSeconds(3) };
        hold.Tick += (_, _) => { hold.Stop(); Enter(); };
        Corner.MouseLeftButtonDown += (_, e) => { hold.Start(); e.Handled = true; };
        Corner.MouseLeave += (_, _) => hold.Stop();
        PreviewMouseUp += (_, _) => hold.Stop();
        PreviewMouseDown += (_, _) => activity = Environment.TickCount64;
        PreviewKeyDown += (_, e) =>
        {
            activity = Environment.TickCount64;
            if (e.Key == Key.F12 && Keyboard.Modifiers == (ModifierKeys.Control | ModifierKeys.Shift))
            {
                e.Handled = true;
                Enter();
            }
        };
    }

    void Enter()
    {
        if (busy || customer != null) return;
        customer = ui;
        ui = new();
        activity = Environment.TickCount64;
        ShowStep(Step.Operator);
    }

    void Leave()
    {
        role = Access.None;
        ui = customer!;
        customer = null;
        if (ui.Screen == Step.Capture)
        {
            Body.Children.Clear();
            Notice.Text = "";
            Capture();
            if (ui.Running)
            {
                Body.Children.RemoveRange(3, 2);
                Add(Btn("Berhenti", () => ShowStep(Step.Capture)));
            }
        }
        else if (ui.Screen == Step.Pay)
        {
            bool paid = settled;
            long idle = ui.Idle;
            ShowStep(Step.Pay);
            ui.Tick(idle, true);
            settled = paid;
        }
        else ShowStep(ui.Screen is Step.Closed or Step.Attract or Step.Maintenance ? Home : ui.Screen);
    }

    void SetPin(bool staff, string? first = null)
    {
        Body.Children.Clear();
        Heading(first != null ? "Ulangi PIN" : staff ? "Buat PIN staf" : "Buat PIN teknisi", "6–12 angka");
        Keypad(false, pin =>
        {
            if (pin.Length < 6) { Notice.Text = "Minimal 6 angka."; return; }
            if (first == null) { SetPin(staff, pin); return; }
            if (pin != first || (staff ? Settings.Local?.Technician : Settings.Local?.Staff)?.Matches(pin) == true)
            {
                SetPin(staff);
                Notice.Text = "PIN berbeda atau sudah digunakan.";
                return;
            }
            var hash = PinHash.Create(pin);
            Settings.Local = staff ? new(Settings.Local?.Technician, hash) : new(hash, Settings.Local?.Staff);
            Settings.Save(flow.ConfigRoot);
            OperatorPanel();
        });
        Add(Btn("Batal", Leave));
    }

    partial void OperatorPanel()
    {
        Body.Children.Clear();
        Notice.Text = "";
        enrollmentOpen = false;
        if (Settings.Local == null && flow.CloudPins is null) { SetPin(false); return; }
        if (role == Access.None)
        {
            Heading("PIN operator");
            Keypad(false, pin =>
            {
                role = Settings.Login(flow.ConfigRoot, pin, DateTimeOffset.UtcNow, flow.CloudPins);
                if (role != Access.None)
                    flow.Audit("login " + (role == Access.Technician ? "technician" : "staff"));
                OperatorPanel();
                if (role == Access.None)
                    Notice.Text = Settings.LockedUntil > DateTimeOffset.UtcNow ? "Terkunci. Coba lagi dalam 5 menit." : "PIN salah.";
            });
            Add(Btn("Batal", Leave));
            return;
        }
        bool tech = role == Access.Technician;
        Heading(tech ? "Teknisi" : "Staf", $"Kamera · {flow.Camera?.Health.State ?? HealthState.Missing}     Printer · {flow.Printer?.Health.State}     Kertas · {flow.Db.Remaining}");
        if (!Healthy) Add(Label("Kamera terputus. Panggil petugas.", 26, "Red"));
        var panel = new StackPanel();
        Add(Scroll(panel, 1210));
        void Item(UIElement item) => panel.Children.Add(item);
        void Save() { Settings.Save(flow.ConfigRoot); flow.Audit("settings"); SendStatusNow(); OperatorPanel(); }
        void Media(int change, string reason) { flow.Db.Adjust(change, reason); SendStatusNow(); OperatorPanel(); }
        if (bridge != null)
        {
            Item(Label("Supervisor · " + (bridge.SupervisorConnected ? "terhubung" : "terputus"), 24,
                bridge.SupervisorConnected ? "Green" : "Red"));
            Item(Label(EnrollmentSummary(), 24));
            Item(Label($"Config · v{bridge.AppliedVersion}" +
                (bridge.PendingVersion is int pending ? $" (v{pending} menunggu idle)" : "") +
                $" · API {bridge.ApiBaseUrl}", 22, "Muted"));
            if (bridge.FrameSyncText is { } frameSyncText) Item(Label(frameSyncText, 22, "Muted"));
            if (bridge.UpdateStatusText is { } updateText) Item(Label(updateText, 24));
            if (bridge.LastDoctorText is { } doctorText) Item(Label(doctorText, 22));
        }
        if (flow.Printer?.Health is { State: not HealthState.Ok } health)
            Item(Label(health.Detail ?? health.Code ?? "Printer tidak tersedia", 24, "Red"));
        if (flow.Attention != null) Item(Label(flow.Attention, 24, "Red"));
        if (flow.Recovering) Item(Label("Memeriksa cetakan sebelumnya…", 24));
        Item(Btn(Settings.Closed ? "Buka kembali" : "Tutup sementara", () => { Settings.Closed = !Settings.Closed; Save(); }));
        Item(Btn("Muat rol · +700", () => { flow.Db.LoadRoll(); SendStatusNow(); OperatorPanel(); }));
        Item(Row(Btn("Rusak · −1", () => Media(-1,"rusak")), Btn("Koreksi · +1", () => Media(1,"koreksi"))));
        Button Test(string title, Layout layout) => Btn(title, () => Run(async () =>
        {
            await flow.Print(frame, [], "asli", layout == Layout.Strip2x6, true, layout);
            OperatorPanel();
            Notice.Text = "Cetak uji selesai.";
        }), false, flow.Printer != null && flow.Job == null && !flow.Recovering && flow.Db.Interrupted().Count == 0 &&
            flow.Db.Remaining >= PrintSpec.For(layout).Cost && flow.Db.Live == null && (!flow.Dev || !Settings.Stall));
        Item(Test("Cetak uji", Layout.FourR));
        if (tech && !flow.Dev)
            Item(Row(Test("Uji strip", Layout.Strip2x6), Test("Uji 6×8", Layout.SixByEight)));
        if (flow.Job != null)
        {
            void Resolve(bool retry) => Run(async () => { await flow.ResolveJob(retry); OperatorPanel(); });
            Item(Row(Btn("Ulangi cetak", () => Resolve(true)), Btn("Batalkan cetak", () => Resolve(false))));
        }
        Item(Btn("Mulai ulang aplikasi", () => { Restart = true; Close(); }, false, flow.Db.Live == null));
        if (tech)
        {
            Item(Row(Btn("PIN staf", () => SetPin(true)), Btn("PIN teknisi", () => SetPin(false))));
            if (bridge != null)
                Item(Btn("Daftarkan booth", OpenEnrollment));
            if (flow.Camera is ISimCamera camera)
                Item(Btn(Healthy ? "Simulasikan kamera terputus" : "Sambungkan kamera", () => { camera.Disconnect(Healthy); OperatorPanel(); }));
            Item(Btn(Settings.Maintenance ? "Akhiri pemeliharaan" : "Pemeliharaan", () => { Settings.Maintenance = !Settings.Maintenance; Save(); }));
            Item(Label("Perangkat · berlaku setelah mulai ulang", 32));
            var choices = flow.CameraChoices.ToList();
            if (!flow.Dev) choices.Insert(0, "");
            int current = choices.IndexOf(Settings.Camera);
            if (!flow.Dev && Settings.Camera == "sim-camera") current = 0;
            string cameraName = current == 0 && !flow.Dev ? "Otomatis" : Settings.Camera;
            Item(Btn("Kamera · " + cameraName, () =>
            {
                Settings.Camera = choices[(current + 1) % choices.Count];
                Save();
            }));
            string driver = flow.Dev ? "sim-printer" : "spooler";
            Item(Btn("Printer · " + Settings.Printer, () => { Settings.Printer = Settings.Printer == driver ? "off" : driver; Save(); }));
            if (flow.Dev)
            Item(Btn("Simulasi macet · " + Settings.Stall, () => { Settings.Stall = !Settings.Stall; Save(); }));
            TextBox Field(string label, string value)
            {
                Item(Label(label,24));
                var box = new TextBox { Text = value, FontSize = 26, Padding = new Thickness(18), MinHeight = 76 };
                Item(box);
                return box;
            }
            if (!flow.Dev)
            {
                var queue = Field("Antrean standar", Settings.Queue);
                var cutQueue = Field("Antrean potong", Settings.CutQueue);
                Item(Btn("Simpan antrean", () =>
                {
                    Settings.Queue = queue.Text.Trim();
                    Settings.CutQueue = cutQueue.Text.Trim();
                    Settings.Printer = "spooler";
                    Save();
                }));
                Item(Btn("Strip · " + Settings.StripMode, () =>
                {
                    Settings.StripMode = Settings.StripMode == "DriverPairs2x6" ? "App4x6TwoUp" : "DriverPairs2x6";
                    Save();
                }));
                Item(Label(flow.Inventory, 22));
                if (flow.Printer != null) Item(Label($"{flow.Printer.Capabilities.Strip} · {flow.Printer.Health.Detail}", 22));
            }
            var data = Field("Folder data", Settings.DataRoot);
            var hot = Field("Folder masuk", Settings.HotFolder);
            Item(Btn("Simpan folder", () =>
            {
                var root = Path.GetFullPath(data.Text, flow.ConfigRoot);
                var inbox = Path.GetFullPath(hot.Text, root);
                if (root == inbox || string.IsNullOrWhiteSpace(data.Text) || string.IsNullOrWhiteSpace(hot.Text))
                    throw new ArgumentException();
                Settings.DataRoot = data.Text;
                Settings.HotFolder = hot.Text;
                Save();
            }));
            Item(Row(Btn("Rotasi · " + Settings.Rotation, () => { Settings.Rotation = (Settings.Rotation + 90) % 360; Save(); }),
                Btn("Skala · " + Settings.Scale + "%", () => { Settings.Scale = Settings.Scale == 100 ? 80 : Settings.Scale + 10; Save(); })));
            Item(Btn("Log · " + Settings.LogLevel, () => { Settings.LogLevel = Settings.LogLevel == "Info" ? "Debug" : "Info"; Save(); }));
            Item(Btn("Doctor", () => Run(async () =>
            {
                await flow.Discover();
                if (bridge != null)
                {
                    string text = await bridge.RunDoctorAsync();
                    OperatorPanel();
                    Notice.Text = text;
                    return;
                }
                var cameraHealth = flow.Camera == null ? "—" : (await flow.Camera.ProbeAsync(default)).State.ToString();
                var printerHealth = flow.Printer == null ? "—" : (await flow.Printer.ProbeAsync(default)).State.ToString();
                OperatorPanel();
                Notice.Text = $"Kamera {cameraHealth} · Printer {printerHealth} · {frames.Length} frame · {flow.Db.Remaining} lembar";
            })));
            var log = Path.Combine(flow.ConfigRoot, "operator.log");
            Item(Label(File.Exists(log) ? string.Join("\n",File.ReadLines(log).TakeLast(5)) : "Log kosong", 22));
            Item(Btn("Ekspor log", () =>
            {
                flow.Audit("export");
                File.Copy(log, Path.Combine(flow.ConfigRoot, "export.log"), true);
                Notice.Text = "Tersimpan · export.log";
            }));
            Item(Label("Jaringan · Luring"));
            string[] offline = bridge == null
                ? ["Lokasi / outlet · Butuh koneksi", "Pendaftaran · Butuh koneksi", "Keluar ke Windows"]
                : ["Lokasi / outlet · Butuh koneksi", "Keluar ke Windows"];
            foreach (var name in offline)
                Item(Btn(name, () => { }, false, false));
        }
        Add(Btn("Kembali ke booth", Leave, true));
    }

    string EnrollmentSummary()
    {
        if (bridge?.Credential is not { } credential) return "Belum terdaftar";
        string? name = bridge.EnrolledOutletName ?? bridge.AppliedConfig?.Outlet?.Name;
        string outlet = string.IsNullOrWhiteSpace(name)
            ? credential.Outlet.Code
            : $"{name} ({credential.Outlet.Code})";
        return $"Terdaftar · {credential.BoothId} · {outlet}";
    }

    void OpenEnrollment()
    {
        if (bridge == null || enrolling) return;
        if (!bridge.SupervisorConnected)
        {
            Notice.Text = "Supervisor terputus — pendaftaran butuh Supervisor terhubung.";
            return;
        }
        EnrollPanel();
    }

    void EnrollPanel()
    {
        if (bridge == null) return;
        enrollmentOpen = true;
        Body.Children.Clear();
        Notice.Text = "";
        Heading("Daftarkan booth", "8 karakter A–Z dan 2–7");
        Add(Label("Supervisor · " + (bridge.SupervisorConnected ? "terhubung" : "terputus"), 24,
            bridge.SupervisorConnected ? "Green" : "Red"));
        Add(Label(bridge.Enrolled && bridge.Credential is { } credential
            ? $"Terdaftar · {credential.BoothId} · {credential.Outlet.Code}"
            : "Belum terdaftar", 24));
        string value = "";
        var display = Add(Label("", 44));
        void Show()
        {
            string shown = value.PadRight(EnrollmentCode.Length, '_');
            display.Text = string.Join(' ', shown.ToCharArray());
        }
        Show();
        var grid = Add(new UniformGrid { Columns = 6 });
        foreach (char letter in EnrollmentCode.Alphabet)
        {
            char chosen = letter;
            var key = Btn(chosen.ToString(), () =>
            {
                if (enrolling) return;
                if (value.Length < EnrollmentCode.Length) value += chosen;
                Show();
            });
            key.FontSize = 30;
            key.MinHeight = 76;
            AutomationProperties.SetAutomationId(key, "Kode " + chosen);
            grid.Children.Add(key);
        }
        var backspace = Btn("⌫", () =>
        {
            if (enrolling) return;
            if (value.Length > 0) value = value[..^1];
            Show();
        });
        backspace.MinHeight = 76;
        AutomationProperties.SetAutomationId(backspace, "⌫");
        grid.Children.Add(backspace);
        var ok = Btn("OK", () =>
        {
            if (enrolling) return;
            if (!EnrollmentCode.TryNormalize(value, out string code))
            {
                Notice.Text = "Kode harus 8 karakter A–Z dan 2–7.";
                return;
            }
            if (!bridge.SupervisorConnected)
            {
                Notice.Text = "Supervisor terputus — pendaftaran butuh Supervisor terhubung.";
                return;
            }
            _ = SubmitEnrollAsync(code);
        }, true);
        ok.MinHeight = 76;
        AutomationProperties.SetAutomationId(ok, "Kode OK");
        grid.Children.Add(ok);
        Add(Row(Btn("Kembali", () =>
        {
            if (enrolling) return;
            OperatorPanel();
        }), Btn("Kembali ke booth", () => { if (!enrolling) Leave(); }, true)));
    }

    async Task SubmitEnrollAsync(string code)
    {
        if (bridge == null || enrolling) return;
        enrolling = true;
        Notice.Text = "Mendaftarkan…";
        try
        {
            var result = await bridge.EnrollAsync(code);
            if (result.Ok)
            {
                string outlet = result.Outlet is { } found ? $"{found.Name} ({found.Code})" : "";
                OperatorPanel();
                Notice.Text = $"Terdaftar · {result.BoothId}" + (outlet == "" ? "" : " · " + outlet);
                SendStatusNow();
            }
            else
            {
                Notice.Text = result.Error ?? "Pendaftaran gagal.";
            }
        }
        catch (Exception error)
        {
            AppLog.Write(flow.ConfigRoot, "enroll ui error: " + error.GetType().Name);
            Notice.Text = "Pendaftaran gagal.";
        }
        finally
        {
            enrolling = false;
        }
    }
}
