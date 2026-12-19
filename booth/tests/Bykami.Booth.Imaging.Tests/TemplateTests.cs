using System.Text.Json;
using SkiaSharp;
using Xunit;

namespace Bykami.Booth.Imaging.Tests;

public sealed class TemplateTests
{
    [Fact]
    public void LayoutsAndManifest()
    {
        Assert.Equal(new SKSizeI(1200, 1800), Template.SheetSize("4r"));
        Assert.Equal(new SKSizeI(600, 1800), Template.SheetSize("strip2x6"));
        Assert.Equal(new SKSizeI(1800, 2400), Template.SheetSize("6x8"));
        Assert.Throws<InvalidDataException>(() => Template.SheetSize("bad"));
        var root = Directory.CreateTempSubdirectory();
        try
        {
            var dir = root.CreateSubdirectory("demo");
            Template Load(int x, string extra = "")
            {
                File.WriteAllText(Path.Combine(dir.FullName, "template.json"), $$$"""
                    {"name":"demo","layout":"4r","cells":[{"x":{{{x}}},"w":1200,"h":1800}]{{{extra}}}}
                    """);
                return Template.LoadDir(root.FullName).Single();
            }
            Assert.Throws<JsonException>(() => Load(0, ",\"typo\":1"));
            Assert.Throws<InvalidDataException>(() => Load(1));
            Assert.Throws<InvalidDataException>(() => Load(0, ",\"overlay\":\"../a.png\"").Asset("overlay"));
            var template = Load(0);
            Assert.Throws<ArgumentException>(() => template.Render([], "asli"));
            string dest = Path.Combine(root.FullName, "prints", "sheet.jpg");
            string[] photos = [Path.Combine(AppContext.BaseDirectory, "Golden", "0.jpg")];
            Assert.Equal(Template.SheetSize("4r"), template.Sheet(photos, "unknown", dest));
            Assert.False(File.Exists(dest + ".part"));
            using var sheet = SKBitmap.Decode(dest);
            using var preview = template.Render(photos, "asli", 180);
            Assert.Equal(120, preview.Width);
            Assert.InRange(Math.Abs(preview.GetPixel(60,90).Red - sheet.GetPixel(600,900).Red), 0, 2);
        }
        finally { root.Delete(true); }
    }
}
