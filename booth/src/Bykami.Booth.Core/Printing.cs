using Bykami.Booth.Core.Devices;
namespace Bykami.Booth.Core;

public sealed record PrintSpec(string Code, int Width, int Height, int Milliseconds, int PerSheet, int Cost)
{
    public static PrintSpec For(Layout layout) => layout switch
    {
        Layout.FourR => new("4r", 1200, 1800, 12400, 1, 1),
        Layout.Strip2x6 => new("strip2x6", 600, 1800, 12400, 2, 1),
        Layout.SixByEight => new("6x8", 1800, 2400, 22000, 1, 2),
        _ => throw new ArgumentOutOfRangeException(nameof(layout))
    };
    public int Fed(int copies) => copies <= 0 ? 0 : 1 + (copies - 1) / PerSheet;
    public int Sheets(int copies) => checked(Fed(copies) * Cost);
    public TimeSpan Budget(int copies) => TimeSpan.FromMinutes(2) + TimeSpan.FromMilliseconds((long)Fed(copies) * PerSheet * Milliseconds);
    public bool Fits(int w, int h, int dpiX, int dpiY) => w <= 0 || h <= 0 || dpiX <= 0 || dpiY <= 0 ||
        (Math.Abs(300.0 * w / dpiX - Width) <= Width * .08 && Math.Abs(300.0 * h / dpiY - Height) <= Height * .08);
    public static string QueueFor(bool cut, string? standard, string? strips)
    {
        var name = cut ? strips : standard;
        return !string.IsNullOrWhiteSpace(name) ? name : throw new InvalidOperationException("Queue missing");
    }
}

public sealed partial class Store
{
    public const int RollSheets = 700, LowMedia = 50;
    public long Remaining => Number("SELECT coalesce(sum(sheets),0) FROM media_entries");
    public void LoadRoll(int sheets = RollSheets)
    {
        ArgumentOutOfRangeException.ThrowIfNegativeOrZero(sheets);
        Execute("INSERT INTO media_entries(id,kind,sheets,created_at) VALUES($0,'load',$1,$2)", Id(), sheets, Now);
    }
    public void Adjust(int change, string reason)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(reason);
        if (change == 0) throw new ArgumentOutOfRangeException(nameof(change));
        Execute("INSERT INTO media_entries(id,kind,sheets,note,created_at) VALUES($0,'adjust',$1,$2,$3)", Id(), change, reason, Now);
    }

    public string Submit(string session, PrintRequest job)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(job.SheetPath);
        ArgumentOutOfRangeException.ThrowIfNegativeOrZero(job.Copies);
        var spec = PrintSpec.For(job.Layout);
        var sheets = spec.Sheets(job.Copies);
        string id = Id();
        Atomic(() =>
        {
            if (State(session) is not ("open" or "closed") || CopiesForSession(session) + job.Copies > Allowance(session))
                throw new InvalidOperationException("Print allowance exceeded");
            long pending = Number("SELECT coalesce(sum(sheets),0) FROM print_jobs WHERE state IN ('queued','printing')");
            if (Remaining - pending < sheets) throw new InvalidOperationException("Insufficient media");
            Execute("""
                INSERT INTO print_jobs(id,session_id,layout,sheet_path,copies,sheets,state,queued_at,cut)
                VALUES($0,$1,$2,$3,$4,$5,'queued',$6,$7)
                """, id, session, spec.Code, job.SheetPath, job.Copies, sheets, Now, job.Cut);
        });
        return id;
    }

    public string? Claim()
    {
        string? id = null;
        Atomic(() =>
        {
            id = Text("SELECT id FROM print_jobs WHERE state='queued' ORDER BY queued_at,rowid LIMIT 1");
            if (id != null) Execute("UPDATE print_jobs SET state='printing',started_at=$1 WHERE id=$0", id, Now);
        });
        return id;
    }
    public void Attach(string id, SpoolTicket ticket)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(ticket.Queue);
        if (Execute("UPDATE print_jobs SET queue=$1,spool_job_id=$2 WHERE id=$0 AND state='printing' AND spool_job_id IS NULL", id, ticket.Queue, ticket.JobId) != 1)
            throw new InvalidOperationException("Cannot attach");
    }
    public Dictionary<string, SpoolTicket> Interrupted() => Query("""
        SELECT id,queue,spool_job_id FROM print_jobs WHERE state='printing' AND queue IS NOT NULL AND spool_job_id IS NOT NULL
        """, r => (Id: r.GetString(0), Ticket: new SpoolTicket(r.GetString(1), r.GetInt32(2)))).ToDictionary(x => x.Id, x => x.Ticket);

    // Call once on startup. Only jobs that never acquired a ticket are known
    // to have no queue handle. Leave the rest for the driver's status poll.
    public Dictionary<string, SpoolTicket> RecoverPrints()
    {
        lock (connection)
        {
            var interrupted = EventsEnabled
                ? Query("""
                    SELECT id,session_id,layout,copies FROM print_jobs
                    WHERE state='printing' AND (queue IS NULL OR spool_job_id IS NULL)
                    """, r => (Id: r.GetString(0), Session: r.GetString(1), Layout: r.GetString(2), Copies: r.GetInt32(3)))
                : [];
            Execute("""
                UPDATE print_jobs SET state='failed',error='Interrupted before spool ticket',finished_at=$0
                WHERE state='printing' AND (queue IS NULL OR spool_job_id IS NULL)
                """, Now);
            foreach (var job in interrupted)
                InsertEvent("evt-" + Id(), "print.failed", job.Session, new Dictionary<string, object>
                {
                    ["layout"] = job.Layout,
                    ["copies"] = job.Copies,
                    ["reason"] = "interrupted"
                }, clock.GetUtcNow());
            return Interrupted();
        }
    }

    public TimeSpan RemainingBudget(string id) => Query(
        "SELECT layout,copies,started_at FROM print_jobs WHERE id=$0", r =>
        {
            var spec = Enum.GetValues<Layout>().Select(PrintSpec.For).Single(s => s.Code == r.GetString(0));
            return spec.Budget(r.GetInt32(1)) - TimeSpan.FromSeconds(Math.Max(0, Now - r.GetInt64(2)));
        }, id).Single();

    public void Fail(string id, string reason)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(reason);
        Atomic(() =>
        {
            if (Execute("UPDATE print_jobs SET state='failed',error=$1,finished_at=$2 WHERE id=$0 AND state='printing'", id, reason, Now) != 1 ||
                !EventsEnabled)
                return;
            var job = Query("SELECT session_id,layout,copies FROM print_jobs WHERE id=$0",
                r => (Session: r.GetString(0), Layout: r.GetString(1), Copies: r.GetInt32(2)), id);
            if (job.Count == 0) return;
            InsertEvent("evt-" + Id(), "print.failed", job[0].Session, new Dictionary<string, object>
            {
                ["layout"] = job[0].Layout,
                ["copies"] = job[0].Copies,
                ["reason"] = EventReason(reason)
            }, clock.GetUtcNow());
        });
    }
    public void Complete(string id) => Atomic(() =>
    {
        if (Execute("UPDATE print_jobs SET state='done',finished_at=$1 WHERE id=$0 AND state='printing'", id, Now) == 1)
        {
            Execute("""
                INSERT INTO media_entries(id,kind,sheets,job_id,created_at)
                SELECT $1,'consume',-sheets,id,$2 FROM print_jobs WHERE id=$0
                """, id, Id(), Now);
            if (EventsEnabled)
            {
                var job = Query("SELECT session_id,layout,copies FROM print_jobs WHERE id=$0",
                    r => (Session: r.GetString(0), Layout: r.GetString(1), Copies: r.GetInt32(2)), id);
                if (job.Count > 0)
                    InsertEvent("evt-" + Id(), "print.done", job[0].Session, new Dictionary<string, object>
                    {
                        ["layout"] = job[0].Layout,
                        ["copies"] = job[0].Copies
                    }, clock.GetUtcNow());
            }
        }
    });
}
