using Bykami.Booth.Core;
using System.Text.Json;
using FlaUI.Core.AutomationElements;
using FlaUI.Core.Capturing;
using FlaUI.UIA3;

var root = Directory.CreateTempSubdirectory().FullName;
Directory.CreateDirectory("screenshots");
using var app = FlaUI.Core.Application.Launch(args[0], $"--dev --root \"{root}\"");
using var automation = new UIA3Automation();
try
{
    var window = app.GetMainWindow(automation, TimeSpan.FromSeconds(30)) ?? throw new TimeoutException("startup");
    FlaUI.Core.AutomationElements.Button Wait(string name)
    {
        var end = Environment.TickCount64 + 90000;
        while (Environment.TickCount64 < end && !app.HasExited)
        {
            Thread.Sleep(250);
            var element = window.FindFirstDescendant(c => c.ByAutomationId(name));
            if (element?.IsEnabled == true) return element.AsButton();
        }
        throw new TimeoutException(name);
    }
    var bounds = window.BoundingRectangle;
    int width = Math.Min(bounds.Width, bounds.Height * 9 / 16);
    var portrait = new Rectangle(bounds.Left + (bounds.Width - width) / 2, bounds.Top, width, bounds.Height);
    void Press(string name, string? screen = null)
    {
        var b = Wait(name);
        if (screen != null)
        {
            Thread.Sleep(750);
            Capture.Rectangle(portrait).ToFile($"screenshots/{screen}.png");
        }
        b.Invoke();
    }
    Press("Rp 45rb sekali sesi", "01-attract");
    Press("Simulasikan pembayaran", "02-pay");
    Press("Lanjut", "03-session");
    Wait("Taplak Gacoan");
    Press("Lanjut", "04-frame");
    Press("Mulai sesi foto", "05-capture");
    Press("Pilih foto (6)", "06-strip");
    for (int i = 1; i <= 6; i++) Press($"Foto {i}");
    Press("Cetak", "07-review");
    Press("Lanjut");
    Press("Kirim ke WhatsApp juga", "08-delivery");
    Wait("Batal");
    Press("Selesai", "09-consent");
    Wait("Selesai");
    Thread.Sleep(800);
    Capture.Rectangle(portrait).ToFile("screenshots/10-done.png");
    Wait("Rp 45rb sekali sesi");
    using var db = Store.Open(Path.Combine(root, "booth.db"));
    var uploads = db.DueOutbox("upload", long.MaxValue)
        .Select(row => JsonSerializer.Deserialize<OutboxUploadPayload>(row.Payload)!)
        .Where(u => u.Kind == "clip").ToArray();
    if (uploads.Length != 6 || uploads.Select(u => u.PhotoId).Distinct().Count() != 6 ||
        uploads.Any(u => !u.LocalOnly || db.ByPhoto(u.PhotoId)?.GifPath != u.Path || !File.Exists(Path.Combine(root, u.Path))))
        throw new InvalidDataException($"Expected six delivered clips, found {uploads.Length}");
    if (Directory.GetFiles(Path.Combine(root,"sim-prints"), "*.jpg").Length != 1) throw new InvalidDataException();
}
finally { if (!app.HasExited) app.Kill(); }
