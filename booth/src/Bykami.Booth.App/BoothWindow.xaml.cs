using System.IO;
using System.Windows;
using System.Windows.Media.Imaging;

namespace Bykami.Booth.App;

public partial class BoothWindow : Window
{
    private enum Screen { Attract, Capture, Review, Delivery }
    private readonly SimFlow flow;
    private readonly CancellationTokenSource stop = new();
    private Screen screen;
    private int takes;
    private int generation;

    internal BoothWindow(SimFlow flow)
    {
        InitializeComponent();
        this.flow = flow;
        Closed += (_, _) => stop.Cancel();
        ShowScreen(Screen.Attract);
    }

    private void ShowScreen(Screen target)
    {
        generation++;
        screen = target;
        var package = flow.Offer;
        (Heading.Text, Caption.Text, Next.Content) = target switch
        {
            Screen.Attract => (package.Name, $"Rp {package.PriceIdr / 1000}rb sekali sesi", "Sentuh untuk mulai"),
            Screen.Capture => ("Ganti gaya!", "", takes == 0 ? "Ambil foto" : "Ambil lagi"),
            Screen.Review => ("Pilih 1 foto", "", "Lanjut"),
            _ => ("Fotomu siap!", "Makasih sudah mampir!", "Selesai")
        };
        Card.Visibility = target is Screen.Capture or Screen.Review ? Visibility.Visible : Visibility.Collapsed;
        Again.Visibility = target == Screen.Review && takes < package.TakeLimit ? Visibility.Visible : Visibility.Collapsed;
        if (target != Screen.Review) Photo.Source = null;
        if (target == Screen.Capture) _ = PreviewAsync(generation);
        if (target == Screen.Delivery) _ = ResetAsync(generation);
    }

    private async Task ResetAsync(int version)
    {
        try
        {
            await Task.Delay(12000, stop.Token);
            if (version == generation) ShowScreen(Screen.Attract);
        }
        catch (OperationCanceledException) { }
    }

    private static BitmapImage Decode(byte[] bytes)
    {
        using var stream = new MemoryStream(bytes);
        var image = new BitmapImage();
        image.BeginInit();
        image.CacheOption = BitmapCacheOption.OnLoad;
        image.StreamSource = stream;
        image.EndInit();
        image.Freeze();
        return image;
    }

    private async Task PreviewAsync(int version)
    {
        try
        {
            await foreach (var frame in flow.Camera.LiveViewAsync(stop.Token))
            {
                if (version != generation) break;
                var image = await Task.Run(() => Decode(frame.Jpeg.ToArray()), stop.Token);
                if (version != generation) break;
                Photo.Source = image;
            }
        }
        catch (OperationCanceledException) { }
        catch (Exception) { if (version == generation) Caption.Text = "Kamera tidak terbaca"; }
    }

    private void Retry(object sender, RoutedEventArgs e) => ShowScreen(Screen.Capture);

    private async void Advance(object sender, RoutedEventArgs e)
    {
        if (!Next.IsEnabled) return;
        Next.IsEnabled = false;
        try
        {
            switch (screen)
            {
                case Screen.Attract:
                    flow.Start();
                    takes = 0;
                    ShowScreen(Screen.Capture);
                    break;
                case Screen.Capture:
                    Caption.Text = "";
                    for (int seconds = takes == 0 ? 5 : 3; seconds > 0; seconds--)
                    {
                        Count.Text = seconds.ToString();
                        await Task.Delay(1000, stop.Token);
                    }
                    Count.Text = "";
                    var capture = flow.CaptureAsync(stop.Token);
                    if (SystemParameters.ClientAreaAnimation) Flash.Visibility = Visibility.Visible;
                    await Task.Delay(320, stop.Token);
                    Flash.Visibility = Visibility.Collapsed;
                    string path = await capture;
                    generation++;
                    Photo.Source = await Task.Run(() => Decode(File.ReadAllBytes(path)), stop.Token);
                    takes++;
                    await Task.Delay(1400, stop.Token);
                    ShowScreen(Screen.Review);
                    break;
                case Screen.Review:
                    flow.Finish();
                    ShowScreen(Screen.Delivery);
                    break;
                case Screen.Delivery:
                    ShowScreen(Screen.Attract);
                    break;
            }
        }
        catch (Exception) { Caption.Text = "Gagal mengambil foto."; }
        finally { Next.IsEnabled = true; }
    }
}
