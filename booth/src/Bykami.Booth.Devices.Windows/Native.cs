using System.ComponentModel;
using System.Runtime.InteropServices;

namespace Bykami.Booth.Devices.Windows;

internal static class Native
{
    const string Spool = "winspool.drv", Gdi = "gdi32.dll";

    [StructLayout(LayoutKind.Sequential)]
    internal struct PrinterInfo2
    {
        public nint Server, Name, Share, Port, Driver, Comment, Location, Mode, Separator, Processor, Type, Parameters, Security;
        public int Attributes, Priority, DefaultPriority, Start, Until, Status, Jobs, Ppm;
    }

    [StructLayout(LayoutKind.Sequential)]
    internal struct JobInfo1
    {
        public int Id;
        public nint Printer, Machine, User, Document, Type, Text;
        public int Status, Priority, Position, Total, Printed;
        public ushort Year, Month, Weekday, Day, Hour, Minute, Second, Milliseconds;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    internal struct DocInfo
    {
        public int Size;
        public string Name;
        public nint Output, Type;
        public int Flags;
    }

    [StructLayout(LayoutKind.Sequential)]
    internal struct BitmapHeader
    {
        public int Size, Width, Height;
        public ushort Planes, Bits;
        public int Compression, Bytes, Xppm, Yppm, Used, Important;
    }

    internal static void VerifyLayouts()
    {
        bool wide = IntPtr.Size == 8;
        if (Marshal.SizeOf<PrinterInfo2>() != (wide ? 136 : 84) ||
            Marshal.SizeOf<JobInfo1>() != (wide ? 96 : 64) ||
            Marshal.SizeOf<DocInfo>() != (wide ? 40 : 20) ||
            Marshal.SizeOf<BitmapHeader>() != 40 ||
            Marshal.OffsetOf<JobInfo1>(nameof(JobInfo1.Status)) != (wide ? 56 : 28))
            throw new TypeLoadException("Unexpected Windows printing ABI");
    }

    [DllImport(Spool, CharSet = CharSet.Unicode, SetLastError = true)]
    internal static extern bool OpenPrinter(string name, out nint handle, nint defaults);
    [DllImport(Spool)] internal static extern bool ClosePrinter(nint handle);
    [DllImport(Spool, CharSet = CharSet.Unicode, SetLastError = true)]
    internal static extern bool EnumPrinters(int flags, nint name, int level, nint buffer, int size, out int needed, out int count);
    [DllImport(Spool, CharSet = CharSet.Unicode, SetLastError = true)]
    internal static extern bool GetPrinter(nint handle, int level, nint buffer, int size, out int needed);
    [DllImport(Spool, CharSet = CharSet.Unicode, SetLastError = true)]
    internal static extern bool GetJob(nint handle, int id, int level, nint buffer, int size, out int needed);
    [DllImport(Spool, CharSet = CharSet.Unicode, SetLastError = true)]
    internal static extern bool SetJob(nint handle, int id, int level, nint info, int command);

    [DllImport(Gdi, CharSet = CharSet.Unicode, SetLastError = true)]
    internal static extern nint CreateDC(string driver, string device, nint output, nint mode);
    [DllImport(Gdi)] internal static extern bool DeleteDC(nint dc);
    [DllImport(Gdi)] internal static extern int GetDeviceCaps(nint dc, int index);
    [DllImport(Gdi, CharSet = CharSet.Unicode, SetLastError = true)]
    internal static extern int StartDoc(nint dc, ref DocInfo info);
    [DllImport(Gdi, SetLastError = true)] internal static extern int StartPage(nint dc);
    [DllImport(Gdi, SetLastError = true)] internal static extern int SetStretchBltMode(nint dc, int mode);
    [DllImport(Gdi, SetLastError = true)] internal static extern bool SetBrushOrgEx(nint dc, int x, int y, nint old);
    [DllImport(Gdi, SetLastError = true)]
    internal static extern int StretchDIBits(nint dc, int x, int y, int w, int h, int sx, int sy, int sw, int sh,
        nint bits, ref BitmapHeader header, int usage, int operation);
    [DllImport(Gdi, SetLastError = true)] internal static extern int EndPage(nint dc);
    [DllImport(Gdi, SetLastError = true)] internal static extern int EndDoc(nint dc);
    [DllImport(Gdi)] internal static extern int AbortDoc(nint dc);

    // Structures contain pointers into the returned allocation. Copy strings/use DEVMODE before freeing.
    internal delegate bool Query(nint buffer, int size, out int needed);
    internal static T Read<T>(Query query, Func<nint, T> consume)
    {
        int size = 0;
        for (int attempt = 0; ; attempt++)
        {
            nint buffer = size == 0 ? 0 : Marshal.AllocHGlobal(size);
            try
            {
                if (query(buffer, size, out int needed)) return consume(buffer);
                int error = Marshal.GetLastPInvokeError();
                if (error != 122 || needed <= size || attempt >= 3) throw new Win32Exception(error);
                size = needed;
            }
            finally { Marshal.FreeHGlobal(buffer); }
        }
    }
}
