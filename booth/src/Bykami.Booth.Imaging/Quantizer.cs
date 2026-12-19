using SkiaSharp;
namespace Bykami.Booth.Imaging;

internal sealed class Histogram
{
    private readonly long[] count = new long[32768];
    private readonly long[,] sums = new long[32768, 3];

    public void Add(SKColor[] pixels)
    {
        foreach (var p in pixels)
        {
            int key = (p.Red >> 3) << 10 | (p.Green >> 3) << 5 | p.Blue >> 3;
            count[key]++;
            sums[key, 0] += p.Red;
            sums[key, 1] += p.Green;
            sums[key, 2] += p.Blue;
        }
    }

    public byte[][] Palette()
    {
        var boxes = new List<int[]> { Enumerable.Range(0, count.Length).Where(i => count[i] > 0).ToArray() };
        long Weight(int[] box) => box.Sum(i => count[i]);
        while (boxes.Count < 255)
        {
            var box = boxes.Where(b => b.Length > 1).MaxBy(Weight);
            if (box == null) break;
            int axis = new[] { 10, 5, 0 }.MaxBy(shift =>
                box.Max(i => i >> shift & 31) - box.Min(i => i >> shift & 31));
            Array.Sort(box, (a, b) => (a >> axis & 31).CompareTo(b >> axis & 31));
            long remaining = Weight(box);
            int cut = 0;
            while (remaining > 0 && cut < box.Length - 1) remaining -= 2 * count[box[cut++]];
            boxes[boxes.IndexOf(box)] = box[..cut];
            boxes.Add(box[cut..]);
        }
        return boxes.Select(b => Enumerable.Range(0, 3)
            .Select(ch => (byte)(b.Sum(i => sums[i, ch]) / Weight(b))).ToArray()).ToArray();
    }
}

internal sealed class Quantizer(int width, int height, byte[][] palette)
{
    private readonly byte[] shown = new byte[width * height];
    private readonly short[] lookup = new short[1 << 18];
    private bool first = true;

    private byte Nearest(ReadOnlySpan<int> values)
    {
        int key = (values[0] >> 2) << 12 | (values[1] >> 2) << 6 | values[2] >> 2;
        if (lookup[key] == 0)
        {
            int best = int.MaxValue;
            for (short i = 0; i < palette.Length; i++)
            {
                int distance = 0;
                for (int c = 0; c < 3; c++)
                {
                    int d = (values[c] & ~3) + 2 - palette[i][c];
                    distance += d * d;
                }
                if (distance >= best) continue;
                best = distance;
                lookup[key] = (short)(i + 1);
            }
        }
        return (byte)(lookup[key] - 1);
    }

    public (SKRectI Bounds, byte[] Pixels) Frame(SKColor[] pixels)
    {
        var output = new byte[shown.Length];
        int left = width, top = height, right = 0, bottom = 0;
        int[] current = new int[(width + 2) * 3], next = new int[current.Length];
        Span<int> v = stackalloc int[3];
        for (int y = 0; y < height; y++)
        {
            int step = y % 2 == 0 ? 1 : -1;
            for (int x = step == 1 ? 0 : width - 1; x >= 0 && x < width; x += step)
            {
                int pos = y * width + x, e = (x + 1) * 3;
                byte previous = shown[pos];
                var p = pixels[pos];
                v[0] = p.Red;
                v[1] = p.Green;
                v[2] = p.Blue;
                bool change = first;
                for (int c = 0; c < 3; c++)
                {
                    change |= Math.Abs(v[c] - palette[previous][c]) > 8;
                    v[c] = Math.Clamp(v[c] + ((current[e + c] + 8) >> 4), 0, 255);
                }
                byte index = change ? Nearest(v) : previous;
                if (!first && index == previous) output[pos] = 255;
                else
                {
                    shown[pos] = output[pos] = index;
                    left = Math.Min(left, x);
                    top = Math.Min(top, y);
                    right = Math.Max(right, x + 1);
                    bottom = Math.Max(bottom, y + 1);
                }
                // Serpentine Floyd-Steinberg, including the pixels kept from the previous frame.
                for (int c = 0; c < 3; c++)
                {
                    int error = v[c] - palette[index][c], j = e + c;
                    current[j + step * 3] += error * 7;
                    next[j - step * 3] += error * 3;
                    next[j] += error * 5;
                    next[j + step * 3] += error;
                }
            }
            (current, next) = (next, current);
            Array.Clear(next);
        }
        first = false;
        return (right == 0 ? new(0, 0, 1, 1) : new(left, top, right, bottom), output);
    }
}
