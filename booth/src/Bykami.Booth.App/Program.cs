using System.Windows;

internal static class Program
{
    [STAThread]
    public static void Main() => new Application().Run(new Window());
}
