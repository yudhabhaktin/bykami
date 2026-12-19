using System.IO;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using Bykami.Booth.Core;
using Bykami.Booth.Core.Cloud;
using Bykami.Booth.Core.Devices;
using Bykami.Booth.Imaging;
using QRCoder;
using SkiaSharp;

namespace Bykami.Booth.App;

public partial class BoothWindow : Window
{
    readonly SimFlow flow;
    readonly BoothBridge? bridge;
    Kiosk ui = new();
    readonly DispatcherTimer timer = new() { Interval = TimeSpan.FromMilliseconds(100) };
    readonly CancellationTokenSource stop = new();
    Template[] frames = [];
    readonly List<string> photos = [], chosen = [];
    Template frame = null!;
    string filter = "asli";
    bool cut = true, busy, holding, settled;
    int version, target;
    long last, poll;
    TextBlock clock = new(), status = new();
    Image live = new();
    readonly Dictionary<string, BitmapImage> thumbnails = [];
    readonly Dictionary<string, BitmapImage> swatches = [];
    bool halt;
    string? deliveryUrl;
    bool deliveryCloud, deliveryLoading, deliverySaved, deliverySending, deliveryForm;
    int deliveryGeneration, deliveryView;
    long statusElapsed;
    bool exiting, pendingExit, pendingRestart, applyingConfig, enrollmentOpen;
    WriteableBitmap? surface;
    byte[] pixels = [];
    int Need => frame.Cells.Length;
    DeviceSettings Settings => flow.Settings;
    Step Home => exiting ? Step.Maintenance :
        flow.IsClosedNow(DateTimeOffset.UtcNow) ? Step.Closed :
        Settings.Maintenance || !flow.Configured || !Healthy || flow.Printer?.Health.State != HealthState.Ok ||
        flow.Recovering || flow.Dev && !flow.Available ? Step.Maintenance : Step.Attract;
    bool Healthy => flow.Camera?.Health.State == HealthState.Ok;

    internal BoothWindow(SimFlow flow, BoothBridge? bridge = null)
    {
        InitializeComponent();
        this.flow = flow;
        this.bridge = bridge;
        RefreshFrames();
        flow.TemplatesChanged += OnTemplatesChanged;
        Stage.LayoutTransform = new RotateTransform(Settings.Rotation);
        Stage.RenderTransformOrigin = new Point(.5,.5);
        Stage.RenderTransform = new ScaleTransform(Settings.Scale / 100d, Settings.Scale / 100d);
        Banner.Visibility = flow.Dev ? Visibility.Visible : Visibility.Collapsed;
        PreviewMouseDown += (_, _) => { if (ui.Screen == Step.Pay) ui.Touch(); };
        ManipulationBoundaryFeedback += (_, e) => e.Handled = true;
        Closed += (_, _) => { timer.Stop(); stop.Cancel(); flow.TemplatesChanged -= OnTemplatesChanged; };
        timer.Tick += (_, _) => Tick();
        last = Environment.TickCount64;
        timer.Start();
        flow.Changed += () =>
        {
            if (Dispatcher.HasShutdownStarted || Dispatcher.HasShutdownFinished) return;
            try
            {
                Dispatcher.BeginInvoke(new Action(() =>
                {
                    if (bridge != null && !exiting) SendStatusNow();
                }));
            }
            catch (Exception error) when (error is InvalidOperationException or TaskCanceledException)
            {
            }
        };
        if (bridge != null)
        {
            bridge.StateChanged += () => { SendStatusNow(); RefreshOperatorIfOpen(); };
            bridge.ConfigApplied += OnConfigApplied;
            bridge.ExitRequested += OnExitRequested;
            bridge.RestartRequested += OnRestartRequested;
        }
        Stage.MouseLeftButtonUp += (_, e) =>
        {
            if (ui.Screen == Step.Attract && flow.Ready && !Corner.IsMouseOver && !e.Handled) Start();
        };
        if (!flow.Dev)
        {
            var debounce = new DispatcherTimer { Interval = TimeSpan.FromSeconds(2) };
            SourceInitialized += (_, _) => ((System.Windows.Interop.HwndSource)PresentationSource.FromVisual(this)).AddHook(
                (nint hwnd, int message, nint wParam, nint lParam, ref bool handled) =>
                {
                    if (message == 0x219) { debounce.Stop(); debounce.Start(); } // WM_DEVICECHANGE
                    return 0;
                });
            debounce.Tick += async (_, _) =>
            {
                debounce.Stop();
                if (busy || flow.Recovering) { debounce.Start(); return; }
                try
                {
                    await flow.Discover();
                    if (flow.Printer != null) await flow.Printer.ProbeAsync(stop.Token);
                }
                catch (OperationCanceledException) when (stop.IsCancellationRequested) { }
            };
            Closed += (_, _) => debounce.Stop();
        }
        SetupOperator();
        ShowStep(Home == Step.Attract ? flow.Resume(photos, ui, ref frame, ref cut) : Home);
    }

    partial void SetupOperator();
    partial void OperatorPanel();

    void RefreshFrames(string? currentId = null)
    {
        frames = flow.Templates.All.OrderBy(t => t.Id).ToArray();
        if (frames.Length == 0) return;
        frame = frames.FirstOrDefault(t => t.Id == currentId)
            ?? frames.FirstOrDefault(t => t.Id == flow.Offer.TemplateId)
            ?? frames[0];
    }

    void OnTemplatesChanged()
    {
        if (Dispatcher.HasShutdownStarted || Dispatcher.HasShutdownFinished) return;
        if (!Dispatcher.CheckAccess())
        {
            try { Dispatcher.BeginInvoke(new Action(OnTemplatesChanged)); }
            catch (Exception error) when (error is InvalidOperationException or TaskCanceledException) { }
            return;
        }
        RefreshFrames(frame?.Id);
        if (ui.Screen == Step.Frame && !busy && customer == null) ShowStep(Step.Frame);
        else if (ui.Screen == Step.Operator && customer != null && !busy && !enrollmentOpen) OperatorPanel();
    }

    static string FormatPrice(int price) => "Rp " + price.ToString("N0", System.Globalization.CultureInfo.GetCultureInfo("id-ID"));

    void SendStatusNow()
    {
        if (bridge == null || !bridge.SupervisorConnected || exiting) return;
        statusElapsed = 0;
        var status = bridge.ComposeStatus(flow.CreateStatusSnapshot(DateTimeOffset.UtcNow));
        _ = bridge.SendStatusAsync(status);
    }

    void RefreshOperatorIfOpen()
    {
        if (bridge == null || busy || enrollmentOpen) return;
        if (ui.Screen == Step.Operator && customer != null && role != Access.None) OperatorPanel();
    }

    void OnConfigApplied()
    {
        if (bridge == null || exiting) return;
        if (ui.Screen == Step.Operator && customer != null)
        {
            RefreshOperatorIfOpen();
            SendStatusNow();
            return;
        }
        if (!busy && ui.Screen is (Step.Attract or Step.Closed or Step.Maintenance))
            ShowStep(Home);
        SendStatusNow();
    }

    void OnExitRequested()
    {
        if (exiting) return;
        if (!busy && flow.IsIdleForExit) _ = PerformExitAsync();
        else pendingExit = true;
    }

    void OnRestartRequested(bool force)
    {
        if (force || !busy && flow.IsIdleForExit)
        {
            Restart = true;
            Close();
            return;
        }
        pendingRestart = true;
    }

    async Task PerformExitAsync()
    {
        if (exiting) return;
        pendingExit = false;
        exiting = true;
        try
        {
            ShowStep(Step.Maintenance);
            if (bridge != null)
            {
                var snapshot = flow.CreateStatusSnapshot(DateTimeOffset.UtcNow) with
                {
                    Closed = false,
                    Maintenance = true
                };
                var status = bridge.ComposeStatus(snapshot);
                using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(2));
                try { await bridge.SendStatusAsync(status, timeout.Token); }
                catch (Exception) { }
            }
        }
        finally
        {
            Close();
        }
    }

    async Task ApplyPendingFromTickAsync()
    {
        if (bridge == null || applyingConfig) return;
        applyingConfig = true;
        try { await bridge.TryApplyPendingAsync(); }
        catch (Exception error) { AppLog.Write(flow.ConfigRoot, "config apply error: " + error.GetType().Name); }
        finally { applyingConfig = false; }
    }

    Brush Ink(string name) => (Brush)FindResource(name + "Brush");
    TextBlock Label(string text, int size = 30, string color = "Ink") => new()
    {
        Text = text, TextAlignment = TextAlignment.Center, FontSize = size, Foreground = Ink(color),
        FontWeight = size >= 36 ? FontWeights.Bold : FontWeights.Normal,
        TextWrapping = TextWrapping.Wrap, Margin = new Thickness(8,12,8,12)
    };

    T Add<T>(T item) where T : UIElement { Body.Children.Add(item); return item; }
    void Heading(string title, string caption = "")
    {
        Add(Label(title, 58));
        if (caption != "") Add(Label(caption, 30, "Muted"));
    }
    Button Btn(string text, Action action, bool primary = false, bool enabled = true)
    {
        var b = new Button { Content = text, Style = (Style)FindResource(primary ? "ButtonBig" : "ButtonSecondary"),
            FontSize = 28, MinHeight = 90, IsEnabled = enabled };
        AutomationProperties.SetAutomationId(b, text);
        b.Click += (_, _) =>
        {
            if (busy) { if (text == "Berhenti") halt = true; return; }
            try { action(); }
            catch (Exception) { Notice.Text = "Terjadi kesalahan. Panggil petugas."; }
        };
        return b;
    }
    static UniformGrid Row(params UIElement[] items)
    {
        var row = new UniformGrid { Rows = 1 };
        foreach (var item in items) row.Children.Add(item);
        return row;
    }

    async void Run(Func<Task> action)
    {
        if (busy) return;
        busy = true;
        try { await action(); }
        catch (Exception)
        {
            ui.Stop();
            if (ui.Screen == Step.Review) Review();
            Notice.Text = ui.Screen == Step.Operator && !flow.Dev
                ? flow.Attention ?? flow.Printer?.Health.Detail ?? "Periksa printer."
                : "Terjadi kesalahan. Panggil petugas.";
        }
        finally { busy = false; }
    }

    void ShowStep(Step step)
    {
        version++;
        if (step != Step.Capture) flow.LeaveCapture();
        ui.Navigate(step, flow.Offer.DurationMinutes);
        if (step != Step.Delivery)
        {
            deliveryUrl = null;
            deliveryCloud = false;
            deliveryLoading = false;
            deliverySaved = false;
            deliverySending = false;
            deliveryForm = false;
            deliveryGeneration = version;
        }
        Body.Children.Clear();
        Notice.Text = "";
        AutomationProperties.SetAutomationId(Body, step.ToString());
        if (SystemParameters.ClientAreaAnimation) ((Storyboard)FindResource("Rise")).Begin(Body);
        var p = flow.Offer;
        switch (step)
        {
            case Step.Attract:
                photos.Clear();
                thumbnails.Clear();
                swatches.Clear();
                chosen.Clear();
                cut = true;
                filter = "asli";
                frame = frames.FirstOrDefault(t => t.Id == p.TemplateId) ?? frames[0];
                if (!flow.Ready)
                {
                    if (!flow.Dev && flow.Configured)
                        Heading("Bayar di kasir dulu, ya", $"{p.Name} · {FormatPrice(p.PriceIdr)} — Pembayaran belum aktif di booth ini.");
                    else Heading("Bayar di kasir dulu, ya", "Pembayaran belum aktif di booth ini.");
                    break;
                }
                Add(new Image { Source = new BitmapImage(new Uri("pack://application:,,,/logo.png")), Height = 118 });
                Add(new Image { Source = (ImageSource)FindResource("Selfie"), Height = 580, Margin = new Thickness(0,48,0,20) });
                Add(Label("Sentuh untuk", 82));
                Hand("mulai");
                Add(Label("Foto sepuasnya, pilih framemu, cetak langsung di tempat."));
                if (!flow.Dev) Add(Label(p.Name, 40));
                Add(Btn(flow.Dev ? "Rp " + p.PriceIdr / 1000 + "rb sekali sesi" : FormatPrice(p.PriceIdr) + " sekali sesi", Start, true));
                break;
            case Step.Pay:
                bool extra = flow.Charge!.Reprint;
                settled = false;
                poll = 0;
                Heading(extra ? "Scan untuk cetak 1 lagi" : "Scan untuk bayar",
                    (extra ? "" : p.Name + " · ") + "Rp " + (extra ? SimFlow.ExtraPrice : p.PriceIdr).ToString("N0", System.Globalization.CultureInfo.GetCultureInfo("id-ID")));
                Add(new Image { Source = Decode(PngByteQRCodeHelper.GetQRCode(flow.Charge.Qr!, QRCodeGenerator.ECCLevel.M, 10)), Height = 480 });
                clock = Add(Label(""));
                Add(Btn("Simulasikan pembayaran", () => { flow.Settle(); settled = true; }, true));
                Add(Btn("Batal", () => { if (!settled) Run(CancelPay); }));
                break;
            case Step.Session:
                Heading("Single Session", $"{p.DurationMinutes} menit di depan kamera · maksimal {p.TakeLimit}x take · 1 cetak");
                Add(Label("Hasil cetak", 40));
                Add(Label("Mau dipotong jadi dua strip, atau utuh satu lembar?"));
                Add(Btn("Cut", () => { cut = true; ShowStep(step); }, cut));
                Add(Label("Dipotong jadi 2 strip 2x6 — satu buat kamu, satu buat dibagi."));
                Add(Btn("No Cut", () => { cut = false; ShowStep(step); }, !cut));
                Add(Label("Utuh satu lembar 4x6, tidak dipotong mesin."));
                Add(Btn("Lanjut", () => ShowStep(Step.Frame), true));
                break;
            case Step.Frame:
                Heading("Pilih frame", $"{frame.Name} — butuh {Need} foto.");
                Add(Sheet(frame, 580));
                var grid = Add(new UniformGrid { Columns = 4 });
                foreach (var t in frames)
                {
                    var button = Btn(t.Name, () => ShowFrame(t), frame == t);
                    button.Content = new StackPanel { Children = { Sheet(t,230), Label(t.Name,18, frame == t ? "Cream" : "Ink"), Label($"{t.Cells.Length} foto",18, frame == t ? "Cream" : "Ink") } };
                    grid.Children.Add(button);
                }
                Add(Btn("Lanjut", () => ShowStep(Step.Capture), true));
                break;
            case Step.Capture: Capture(); break;
            case Step.Review: Review(); break;
            case Step.Delivery: EnterDelivery(); break;
            case Step.Done:
                Sprig();
                Hand("Makasih");
                Heading("sudah mampir!", "Ambil hasil cetakmu di bawah layar.");
                Add(Label("#SobatKAMi", 26, "Muted"));
                Add(Btn("Selesai", () => ShowStep(Home)));
                break;
            case Step.Closed: Heading("Booth tutup sementara"); break;
            case Step.Maintenance:
                Heading(exiting || Settings.Maintenance ? "Sebentar, booth sedang diperbarui…" :
                    !flow.Configured ? "Booth belum dikonfigurasi" :
                    flow.Recovering ? "Memeriksa cetakan sebelumnya…" :
                    flow.Printer?.Health.State != HealthState.Ok ? "Printer tidak tersedia. Panggil petugas." :
                    !Healthy ? "Kamera terputus. Panggil petugas." :
                    flow.Db.Remaining < p.PrintCopies ? "Kertas habis. Panggil petugas." : "Printer tidak tersedia. Panggil petugas.");
                if (!flow.Configured && !flow.Dev)
                    Add(Label("Daftarkan booth lewat menu operator teknisi.", 26, "Muted"));
                break;
            case Step.Operator: OperatorPanel(); break;
        }
        if (bridge != null && !exiting) SendStatusNow();
    }

    void Start()
    {
        if (exiting || pendingExit || pendingRestart) return;
        if (!flow.Configured || flow.IsClosedNow(DateTimeOffset.UtcNow))
        {
            ShowStep(Home);
            return;
        }
        Run(async () => { await flow.Buy(); ShowStep(Step.Pay); });
    }
    void ShowFrame(Template t) { frame = t; ShowStep(Step.Frame); }
    async Task CancelPay()
    {
        await flow.CancelCharge();
        ShowStep(flow.Charge!.Reprint ? Step.Review : Home);
    }
    void Hand(string text) => Add(Label(text, 102, "Red")).FontFamily = (FontFamily)FindResource("HandFont");
    void Sprig() => Add(new System.Windows.Shapes.Path
    {
        Data = Geometry.Parse("M50 94 C46 70 48 44 58 12 M49 74 C34 72 26 62 27 50 C40 51 48 60 49 74 Z M52 56 C66 50 72 39 69 27 C57 31 51 42 52 56 Z M54 38 C42 33 34 24 36 13 C47 17 54 27 54 38 Z"),
        Stroke = Ink("Green"), Fill = Ink("Accent2"), StrokeThickness = 6, Height = 205, Stretch = Stretch.Uniform
    });

    static BitmapImage Decode(byte[] bytes, int width = 0)
    {
        using var stream = new MemoryStream(bytes);
        var image = new BitmapImage();
        image.BeginInit();
        image.DecodePixelWidth = width;
        image.CacheOption = BitmapCacheOption.OnLoad;
        image.StreamSource = stream;
        image.EndInit();
        image.Freeze();
        return image;
    }

    Image Sheet(Template template, int height)
    {
        var view = new Image { Height = height };
        var paths = chosen.ToArray();
        var effect = filter;
        async Task Render()
        {
            try
            {
                view.Source = await Task.Run(() =>
                {
                    using var sheet = template.Preview(paths, effect, height);
                    using var data = sheet.Encode(SKEncodedImageFormat.Png, 100);
                    return Decode(data.ToArray());
                });
            }
            catch (Exception) { Notice.Text = "Gagal menampilkan frame."; }
        }
        _ = Render();
        return view;
    }

    static string TimeLeft(long seconds) => $"{seconds / 60}:{seconds % 60:00}";
    void Tick()
    {
        long now = Environment.TickCount64, elapsed = now - last;
        last = now;
        if (bridge != null)
        {
            statusElapsed += elapsed;
            if (statusElapsed >= 5000)
            {
                statusElapsed = 0;
                SendStatusNow();
            }
            if (exiting) return;
            if (pendingExit && !busy && flow.IsIdleForExit)
            {
                _ = PerformExitAsync();
                return;
            }
            if (pendingRestart && !busy && flow.IsIdleForExit)
            {
                pendingRestart = false;
                Restart = true;
                Close();
                return;
            }
            if (!busy && bridge.HasPendingApply && flow.IsIdleForConfig && !applyingConfig)
                _ = ApplyPendingFromTickAsync();
        }
        if (!flow.Dev && !busy && ui.Screen is (Step.Attract or Step.Maintenance or Step.Closed) && ui.Screen != Home)
            ShowStep(Home);
        if (ui.Screen == Step.Operator && flow.Attention != null) Notice.Text = "Printer · " + flow.Attention;
        if (ui.Screen == Step.Operator && !busy && now - activity > 120000) { Leave(); return; }
        bool timeout = ui.Tick(elapsed, Healthy);
        if (busy) return;
        if (ui.Screen == Step.Done && timeout) ShowStep(Home);
        else if (ui.Screen == Step.Pay)
        {
            clock.Text = "Berlaku " + TimeLeft(Math.Max(0, flow.Charge!.Expires - DateTimeOffset.UtcNow.ToUnixTimeSeconds()));
            if (timeout && !settled) { Run(CancelPay); return; }
            if ((poll += elapsed) < Kiosk.PollMs) return;
            poll = 0;
            Run(async () =>
            {
                var charge = await flow.Poll();
                if (charge.State == ChargeState.Settled)
                {
                    if (charge.Reprint) await Print();
                    else ShowStep(Step.Session);
                }
                else if (charge.State != ChargeState.Pending)
                {
                    await CancelPay();
                    Notice.Text = "Waktu pembayaran habis. Silakan mulai lagi.";
                }
            });
        }
        else if (ui.Screen == Step.Capture)
        {
            clock.Text = $"{flow.Offer.Name} · {frame.Name}    {photos.Count} / {Need} foto    ·    " + TimeLeft((ui.Remaining + 999) / 1000);
            if (!Healthy && now / 1000 != (now - elapsed) / 1000) flow.Remember(frame, cut, ui.Remaining);
            if (!Healthy) { status.Text = "Kamera terputus. Panggil petugas."; return; }
            if (!ui.Running && status.Text.StartsWith("Kamera terputus")) status.Text = "Berdiri di depan layar, ya.";
            if (ui.Remaining == 0)
            {
                ui.Stop();
                if (photos.Count > 0) ShowStep(Step.Review);
                else status.Text = "Waktu sesi habis dan belum ada foto. Panggil petugas, ya.";
            }
            else if (ui.Running)
            {
                status.Text = ((ui.Countdown + 999) / 1000).ToString();
                if (ui.Countdown == 0) Run(Shoot);
            }
        }
    }

    void Capture()
    {
        flow.Remember(frame, cut, ui.Remaining);
        int n = photos.Count;
        clock = Add(Label("",40));
        live = Add(new Image { Height = 640, Stretch = Stretch.UniformToFill });
        status = Add(Label(n >= flow.Offer.TakeLimit ? "Sudah mencapai batas take. Lanjut pilih foto." :
            flow.Camera?.Capabilities.NeedsExternalTrigger == true ? "Tekan tombol kamera setelah hitung mundur." :
            n == 0 ? $"Foto otomatis — {Need} kali, tidak usah pegang layar." :
            n >= Need ? "Sudah cukup! Ulangi kalau mau gaya lain, atau lanjut pilih foto." :
            $"Frame ini butuh {Need} foto — sudah {n}."));
        Add(Btn(n == 0 ? "Mulai sesi foto" : n >= Need ? "Ulangi foto" : $"Lanjut ({Need-n} lagi)", () =>
        {
            halt = false;
            target = Kiosk.Target(n, Need, flow.Offer.TakeLimit);
            ui.Count(true);
            status.FontSize = 72;
            Body.Children.RemoveRange(3, 2);
            Add(Btn("Berhenti", () => ShowStep(Step.Capture)));
        }, true, n < flow.Offer.TakeLimit && ui.Remaining > 0));
        Add(Btn($"Pilih foto ({n})", () => ShowStep(Step.Review), false, n > 0));
        if (flow.Camera?.Capabilities.LiveView == true) _ = Preview(version);
    }

    async Task Preview(int generation)
    {
        try
        {
            while (generation == version && !stop.IsCancellationRequested)
            {
                await foreach (var f in flow.StartPreview().Preview.ReadAllAsync(stop.Token))
                {
                    if (generation != version) return;
                    if (holding) continue;
                    var image = await Task.Run(() => Decode(f.Jpeg.ToArray()));
                    if (holding || generation != version) continue;
                    if (surface == null || surface.PixelWidth != image.PixelWidth || surface.PixelHeight != image.PixelHeight || surface.Format != image.Format)
                    {
                        surface = new WriteableBitmap(image);
                        pixels = new byte[image.PixelHeight * ((image.PixelWidth * image.Format.BitsPerPixel + 7) / 8)];
                    }
                    int stride = pixels.Length / image.PixelHeight;
                    image.CopyPixels(pixels, stride, 0);
                    surface.WritePixels(new Int32Rect(0,0,image.PixelWidth,image.PixelHeight), pixels, stride, 0);
                    live.Source = surface;
                }
                if (generation == version) flow.LeaveCapture();
                await Task.Delay(250, stop.Token);
            }
        }
        catch (OperationCanceledException) { }
        catch (Exception) { if (generation == version) Notice.Text = "Kamera tidak terbaca"; }
    }

    async Task Shoot()
    {
        holding = true;
        try
        {
            if (flow.Camera?.Capabilities.LiveView == false)
            {
                status.FontSize = 44;
                status.Text = flow.Camera.Capabilities.NeedsExternalTrigger
                    ? "Tekan tombol kamera sekarang" : "Foto akan muncul otomatis setelah diambil.";
            }
            var capture = flow.CaptureAsync(stop.Token);
            if (SystemParameters.ClientAreaAnimation) live.Opacity = 0;
            await Task.Delay(Kiosk.FlashMs);
            live.Opacity = 1;
            string path = await capture;
            photos.Add(path);
            live.Source = await Task.Run(() => Decode(File.ReadAllBytes(path)));
            status.Text = $"{photos.Count} / {target}   Ganti gaya!";
            status.FontSize = 44;
            if (!halt && photos.Count < target)
            {
                for (int ms = 0; !halt && ms < Kiosk.HoldMs; ms += 100) await Task.Delay(100);
                if (halt) ShowStep(Step.Capture);
                else ui.Count(false);
            }
            else ShowStep(Step.Capture);
        }
        catch (Exception) { ShowStep(Step.Capture); Notice.Text = "Gagal mengambil foto."; }
        finally { holding = false; }
    }

    BitmapImage Thumb(string path)
    {
        if (!thumbnails.TryGetValue(path, out var image))
            thumbnails[path] = image = Decode(File.ReadAllBytes(path), 145);
        return image;
    }

    BitmapImage Swatch(string id)
    {
        if (swatches.TryGetValue(id, out var image)) return image;
        using var photo = SKBitmap.Decode(photos[0]);
        using var sample = new SKBitmap(120,80);
        using var canvas = new SKCanvas(sample);
        using var matrix = Imaging.Template.Filter(id);
        using var paint = new SKPaint { ColorFilter = matrix };
        Imaging.Template.DrawCover(canvas, SKRectI.Create(120,80), photo, paint);
        using var data = sample.Encode(SKEncodedImageFormat.Png,100);
        return swatches[id] = Decode(data.ToArray());
    }

    void Review()
    {
        Body.Children.Clear();
        Heading($"Pilih {Need} foto", $"{chosen.Count} / {Need}");
        Add(Sheet(frame, 612));
        var filters = Add(new UniformGrid { Rows = 1 });
        foreach (string id in new[] { "asli", "hitam-putih", "sepia", "hangat", "dingin", "pudar" })
        {
            var b = Btn(id, () => { filter = id; Review(); }, filter == id);
            b.FontSize = 17;
            b.Content = new StackPanel { Children = {
                new Image { Height = 60, Source = Swatch(id) },
                new TextBlock { Text = id == "hitam-putih" ? "Hitam Putih" : char.ToUpperInvariant(id[0]) + id[1..], TextAlignment = TextAlignment.Center }
            }};
            filters.Children.Add(b);
        }
        var strip = new UniformGrid { Columns = 5 };
        foreach (string path in photos)
        {
            int order = chosen.IndexOf(path) + 1;
            var b = Btn("Foto " + (photos.IndexOf(path) + 1), () =>
            {
                if (!chosen.Remove(path) && chosen.Count < Need) chosen.Add(path);
                Review();
            }, order > 0);
            b.Content = new StackPanel { Children = {
                new Image { Height = 90, Source = Thumb(path) },
                new TextBlock { Text = order == 0 ? "" : order.ToString(), FontSize = 18, TextAlignment = TextAlignment.Center }
            }};
            strip.Children.Add(b);
        }
        Add(Scroll(strip, 490));
        if (flow.Job != null) { Add(Label("Cetak gagal. Panggil petugas.")); return; }
        if (flow.Printed > 0) Add(Label($"Cetakan ke-{flow.Printed} sudah keluar. Mau satu lagi? Rp 15.000 per lembar."));
        Add(Row(flow.Printed > 0 ? Btn("Lanjut", () => ShowStep(Step.Delivery)) :
            Btn("Foto lagi", () => { chosen.Clear(); ShowStep(Step.Capture); }, false, ui.Remaining > 0 && photos.Count < flow.Offer.TakeLimit),
            Btn(flow.CanPrint ? "Cetak" : "Cetak 1 lagi · Rp 15.000", () => Run(async () =>
            {
                if (flow.CanPrint) await Print();
                else { await flow.Buy(true); ShowStep(Step.Pay); }
            }), true, chosen.Count == Need)));
    }

    static ScrollViewer Scroll(UIElement child, int height) => new()
    {
        Content = child, MaxHeight = height, PanningMode = PanningMode.VerticalOnly, VerticalScrollBarVisibility = ScrollBarVisibility.Auto
    };

    async Task Print()
    {
        Body.Children.Clear();
        Heading("Sedang mencetak…", "Ambil hasil cetak di bawah layar.");
        await flow.Print(frame, chosen.ToArray(), filter, cut);
        ShowStep(Step.Review);
    }

    void Keypad(bool phone, Action<string> submit, Action<string>? changed = null)
    {
        string value = "";
        var display = Add(Label(phone ? "0812…" : "PIN", 42));
        var pad = Add(new UniformGrid { Columns = 3, Width = 620 });
        foreach (string key in "1 2 3 4 5 6 7 8 9 ⌫ 0 OK".Split())
            pad.Children.Add(Btn(key, () =>
            {
                if (key == "OK") { submit(value); return; }
                if (key == "⌫") value = value.Length == 0 ? "" : value[..^1];
                else if (value.Length < (phone ? 16 : 12)) value += key;
                display.Text = phone ? value : new string('●', value.Length);
                changed?.Invoke(value);
            }, key == "OK"));
    }

    void EnterDelivery()
    {
        deliveryUrl = null;
        deliveryCloud = false;
        deliveryLoading = false;
        deliverySaved = false;
        deliverySending = false;
        deliveryForm = false;
        deliveryGeneration = version;
        string? sessionId = flow.CurrentSession;
        if (sessionId != null && (flow.Dev || flow.DigitalDeliveryEnabled))
        {
            int queued = flow.EnqueueDeliveryUploads(chosen.ToArray());
            if (queued > 0) bridge?.SignalOutbox();
        }
        if (bridge is { Enrolled: true } && flow.DigitalDeliveryEnabled && !string.IsNullOrWhiteSpace(sessionId))
        {
            deliveryCloud = true;
            deliveryLoading = true;
            _ = LoadDeliveryGalleryAsync(deliveryGeneration, sessionId!);
        }
        Delivery(false);
    }

    async Task LoadDeliveryGalleryAsync(int generation, string sessionId)
    {
        if (bridge == null) return;
        string? url = null;
        try
        {
            url = await bridge.CreateGalleryForDeliveryAsync(sessionId, stop.Token);
        }
        catch (OperationCanceledException) when (stop.IsCancellationRequested)
        {
            return;
        }
        catch (Exception error)
        {
            AppLog.Write(flow.ConfigRoot, "gallery ui error: " + error.GetType().Name);
        }
        void Apply()
        {
            if (generation != version || ui.Screen != Step.Delivery) return;
            deliveryLoading = false;
            deliveryUrl = url;
            Delivery(deliveryForm);
        }
        if (Dispatcher.HasShutdownStarted || Dispatcher.HasShutdownFinished) return;
        try
        {
            if (Dispatcher.CheckAccess()) Apply();
            else _ = Dispatcher.BeginInvoke(new Action(Apply));
        }
        catch (Exception error) when (error is InvalidOperationException or TaskCanceledException)
        {
        }
    }

    void Delivery(bool form)
    {
        deliveryForm = form;
        deliveryView++;
        Body.Children.Clear();
        Notice.Text = "";
        Heading("Fotomu siap!", $"{chosen.Count} foto, tinggal dibawa pulang. Cetakannya sudah keluar di bawah layar.");
        bool galleryReady = deliveryCloud && deliveryUrl != null;
        if (galleryReady)
        {
            try
            {
                Add(new Image
                {
                    Source = Decode(PngByteQRCodeHelper.GetQRCode(deliveryUrl!, QRCodeGenerator.ECCLevel.M, 10)),
                    Height = form ? 220 : 420
                });
                Add(Label("Scan buat simpan", 34));
                Add(Label("Arahkan kamera HP ke kode ini. Nggak perlu ketik apa-apa.", 24, "Muted"));
                Add(Label($"Foto tersimpan {flow.RetentionDays} hari, setelah itu terhapus otomatis. Siapa pun yang punya link bisa membukanya — bagikan seperlunya.", 22, "Muted"));
            }
            catch (Exception)
            {
                deliveryUrl = null;
                galleryReady = false;
                Add(Label("Booth ini belum bisa kirim file digital. Cetakanmu sudah keluar di bawah layar — kalau mau filenya, tinggalkan nomor WhatsApp di bawah."));
            }
        }
        else if (deliveryCloud && deliveryLoading)
        {
            Add(Label("Menyiapkan QR…", 30, "Muted"));
        }
        else
        {
            Add(Label("Booth ini belum bisa kirim file digital. Cetakanmu sudah keluar di bawah layar — kalau mau filenya, tinggalkan nomor WhatsApp di bawah."));
        }
        if (deliverySaved)
            Add(Label("Link dikirim lewat WhatsApp.", 28, "Green"));
        bool canUse = bridge != null && galleryReady;
        if (form)
        {
            Add(Label("Nomor WhatsApp", 36));
            string phoneValue = "";
            Button? submit = null;
            CheckBox? consentBox = null;
            TextBlock errorLabel = Label("", 24, "Red");
            void UpdateSubmit()
            {
                if (submit is not null)
                    submit.IsEnabled = canUse && !deliverySending &&
                        consentBox?.IsChecked == true && phoneValue.Trim().Length > 0;
            }
            async Task Send(string number)
            {
                if (!canUse || deliverySending || bridge is null ||
                    string.IsNullOrWhiteSpace(flow.CurrentSession) || string.IsNullOrWhiteSpace(number))
                    return;
                int generation = version;
                int view = deliveryView;
                string sessionId = flow.CurrentSession!;
                deliverySending = true;
                errorLabel.Text = "";
                UpdateSubmit();
                DeliverySubmitResult result;
                try
                {
                    result = await bridge.RequestDeliveryAsync(sessionId, number, flow.ConsentVersion, stop.Token);
                }
                catch (Exception error)
                {
                    AppLog.Write(flow.ConfigRoot, "delivery ui error: " + error.GetType().Name);
                    result = new DeliverySubmitResult(false, DeliveryMessages.Generic);
                }
                if (generation != version || ui.Screen != Step.Delivery) return;
                deliverySending = false;
                if (result.Ok)
                {
                    deliverySaved = true;
                    Delivery(false);
                    return;
                }
                if (view == deliveryView && deliveryForm)
                {
                    errorLabel.Text = result.Message;
                    UpdateSubmit();
                }
                else
                {
                    Notice.Text = result.Message;
                }
            }
            Keypad(true, number =>
            {
                phoneValue = number;
                if (!canUse)
                {
                    Notice.Text = "Pengiriman belum aktif.";
                    return;
                }
                _ = Send(number);
            }, value =>
            {
                phoneValue = value;
                UpdateSubmit();
            });
            Add(errorLabel);
            consentBox = new CheckBox
            {
                Content = Label("Saya setuju foto dan nomor saya diproses untuk mengirim file ini. (wajib)", 23),
                MinHeight = 76,
                VerticalContentAlignment = VerticalAlignment.Center,
                IsChecked = false
            };
            consentBox.Checked += (_, _) => UpdateSubmit();
            consentBox.Unchecked += (_, _) => UpdateSubmit();
            Add(consentBox);
            // Kept visually from the kiosk copy; POST /deliveries has no
            // marketing-consent field, so this box is not sent.
            Add(new CheckBox
            {
                Content = Label("Boleh kirimi aku info promo KAMi. Bisa berhenti kapan saja. (opsional)", 23),
                MinHeight = 76,
                VerticalContentAlignment = VerticalAlignment.Center,
                IsChecked = false
            });
            Add(Label("Di bawah 18 tahun? Minta pendampingan orang tua atau wali.", 24, "Muted"));
            if (!canUse)
                Add(Label(deliveryCloud && deliveryLoading
                    ? "Menyiapkan QR…"
                    : "Pengiriman belum aktif. Nomor tidak disimpan.", 24, "Muted"));
            submit = Btn("Kirim", () =>
            {
                if (!canUse || deliverySending) return;
                _ = Send(phoneValue);
            }, true, false);
            UpdateSubmit();
            Add(Row(Btn("Batal", () => Delivery(false)), submit));
        }
        else if (!deliverySaved && (galleryReady || !deliveryCloud))
        {
            Add(Btn("Kirim ke WhatsApp juga", () => Delivery(true)));
        }
        Add(Btn("Selesai", () => { flow.Finish(); ShowStep(Step.Done); }, true));
    }
}
