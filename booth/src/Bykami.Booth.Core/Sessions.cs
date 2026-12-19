using Bykami.Booth.Core.Devices;
namespace Bykami.Booth.Core;

public sealed record Package(string Id, string Name, int PriceIdr, int DurationMinutes, int TakeLimit, string TemplateId, int PrintCopies)
{
    public void Validate()
    {
        if (string.IsNullOrWhiteSpace(Id) || string.IsNullOrWhiteSpace(Name) || PriceIdr <= 0 ||
            TakeLimit <= 0 || PrintCopies <= 0 || string.IsNullOrWhiteSpace(TemplateId))
            throw new ArgumentException("Invalid package");
    }
}

public sealed class Catalog(IEnumerable<Package> packages)
{
    private readonly Dictionary<string, Package> items = packages.ToDictionary(p =>
    {
        p.Validate();
        return p.Id;
    });
    public static Catalog Embedded()
    {
        using var stream = typeof(Catalog).Assembly.GetManifestResourceStream("catalog/packages.json")!;
        return new(System.Text.Json.JsonSerializer.Deserialize<Package[]>(stream, new System.Text.Json.JsonSerializerOptions
        {
            PropertyNamingPolicy = System.Text.Json.JsonNamingPolicy.SnakeCaseLower
        })!);
    }

    public Package Only => items.Values.Single();
    public Package Get(string id) => items[id];
}

public sealed class AlreadyOpenException() : InvalidOperationException("AlreadyOpen");
public enum Shutter { Ready, NotPaid, TakeLimit, NotOpen }

public sealed partial class Store
{
    public string Start(string outlet, Package package, IPaymentProvider? provider)
    {
        if (provider == null) throw new InvalidOperationException("Pembayaran belum aktif di booth ini.");
        var p = package.TakeLimit <= 0 ? package with { TakeLimit = 15 } : package;
        p.Validate();
        string id = Id();
        try
        {
            Execute("""
                INSERT INTO sessions(id,outlet_id,state,package_id,package_name,price_idr,template_id,print_copies,take_limit,opened_at,share_token)
                VALUES($0,$1,'awaiting_payment',$2,$3,$4,$5,$6,$7,$8,$9)
                """, id, outlet, p.Id, p.Name, p.PriceIdr, p.TemplateId, p.PrintCopies, p.TakeLimit, Now, Id());
        }
        catch (Microsoft.Data.Sqlite.SqliteException ex) when (ex.SqliteExtendedErrorCode == 2067 && Live != null)
        {
            throw new AlreadyOpenException();
        }
        return id;
    }

    public string? Live => Text("SELECT id FROM sessions WHERE state IN ('awaiting_payment','open')");
    public string? State(string id) => Text("SELECT state FROM sessions WHERE id=$0", id);
    public string? ShareToken(string id) => Text("SELECT share_token FROM sessions WHERE id=$0", id);
    public string? ByShareToken(string token) => Text("SELECT id FROM sessions WHERE share_token=$0", token);
    public void MarkPaid(string id)
    {
        if (Execute("UPDATE sessions SET state='open',paid_at=$1 WHERE id=$0 AND state='awaiting_payment'", id, Now) == 0 && State(id) == null)
            throw new KeyNotFoundException();
    }
    public void Close(string id)
    {
        Atomic(() =>
        {
            if (Execute("UPDATE sessions SET state='closed',closed_at=$1 WHERE id=$0 AND state='open'", id, Now) == 0)
            {
                if (State(id) != "closed") throw new InvalidOperationException("Not open");
                return;
            }
            if (EventsEnabled)
                InsertEvent("evt-" + Id(), "session.closed", id, EmptyEventData, clock.GetUtcNow());
        });
    }
    public void Abandon(string id)
    {
        if (Execute("UPDATE sessions SET state='abandoned',closed_at=$1 WHERE id=$0 AND state='awaiting_payment'", id, Now) == 0)
            throw new InvalidOperationException("Not awaiting payment");
    }

    public void RecordDelivery(string id, string phone, string consentVersion, bool marketing = false)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(phone);
        ArgumentException.ThrowIfNullOrWhiteSpace(consentVersion);
        if (Execute("""
            UPDATE sessions SET phone=$1, consent_version=$2, consented_at=$3, marketing_consent=$4 WHERE id=$0
            """, id, phone, consentVersion, Now, marketing) != 1)
            throw new KeyNotFoundException();
    }

    public long Takes(string id) => Number("SELECT count(*) FROM photos WHERE session_id=$0", id);
    public Shutter MayFire(string id)
    {
        lock (connection)
            return State(id) switch
            {
                "awaiting_payment" => Shutter.NotPaid,
                "open" => Takes(id) >= Number("SELECT take_limit FROM sessions WHERE id=$0", id) ? Shutter.TakeLimit : Shutter.Ready,
                _ => Shutter.NotOpen
            };
    }

    public string? Attribute(long captured) => Text("""
        SELECT id FROM sessions WHERE state='open' AND opened_at <= $0
        UNION ALL SELECT id FROM (
            SELECT id FROM sessions WHERE state='closed' AND opened_at <= $0 AND $0 <= closed_at+20
            ORDER BY closed_at DESC,rowid DESC LIMIT 1
        ) LIMIT 1
        """, captured);

    public long SettledReprints(string id) => Number("SELECT count(*) FROM payments WHERE session_id=$0 AND kind='reprint' AND state='settled'", id);
    public long Allowance(string id) => Number("SELECT print_copies FROM sessions WHERE id=$0", id) + SettledReprints(id);
    public long CopiesForSession(string id) => Number("SELECT coalesce(sum(copies),0) FROM print_jobs WHERE session_id=$0 AND state!='failed'", id);
}
