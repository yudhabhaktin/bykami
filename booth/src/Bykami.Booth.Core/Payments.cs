using Bykami.Booth.Core.Devices;
using System.Collections.Concurrent;
namespace Bykami.Booth.Core;

public sealed class SimPayment(TimeProvider clock, TimeSpan autoSettle = default) : IPaymentProvider
{
    private readonly ConcurrentDictionary<string, (ChargeState State, DateTimeOffset Created)> charges = new();
    public string Id => "sim";
    public Task<Charge> CreateAsync(ChargeRequest r, CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        string external = Guid.NewGuid().ToString("N");
        charges[external] = (ChargeState.Pending, clock.GetUtcNow());
        return Task.FromResult(new Charge(external, $"00020101021226SIMULATED.BYKAMI.{external}5802ID5405{r.AmountIdr}"));
    }
    public void Resolve(string external, ChargeState state)
    {
        var old = charges[external];
        if (old.State == ChargeState.Pending) charges.TryUpdate(external, (state, old.Created), old);
    }
    public Task<ChargeState> StatusAsync(string external, CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        if (autoSettle > TimeSpan.Zero && clock.GetUtcNow() - charges[external].Created >= autoSettle)
            Resolve(external, ChargeState.Settled);
        return Task.FromResult(charges[external].State);
    }
    public Task CancelAsync(string external, CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        Resolve(external, ChargeState.Failed);
        return Task.CompletedTask;
    }
}

public sealed record Payment(string Id, string Session, string ExternalId, string? Qr, ChargeState State, long Expires, bool Reprint);

public sealed partial class Store
{
    private readonly SemaphoreSlim creating = new(1, 1);
    public Payment PaymentById(string id) => Query("""
        SELECT id,session_id,external_id,qr_payload,state,expires_at,kind FROM payments WHERE id=$0
        """, r => new Payment(r.GetString(0), r.GetString(1), r.GetString(2), r[3] as string,
            Enum.Parse<ChargeState>(r.GetString(4), true), r.GetInt64(5), r.GetString(6) == "reprint"), id).Single();

    public Payment? Latest(string session) =>
        Text("SELECT id FROM payments WHERE session_id=$0 ORDER BY created_at DESC,rowid DESC LIMIT 1", session) is string id ? PaymentById(id) : null;

    public async Task<Payment> CreateAsync(string session, int amount, IPaymentProvider provider, bool reprint = false, CancellationToken ct = default)
    {
        ArgumentOutOfRangeException.ThrowIfNegativeOrZero(amount);
        await creating.WaitAsync(ct);
        try
        {
            if (reprint)
            {
                if (State(session) is not ("open" or "closed") || Allowance(session) > CopiesForSession(session))
                    throw new InvalidOperationException("No reprint due");
                if (Latest(session) is { Reprint: true, State: ChargeState.Pending } prior)
                {
                    var refreshed = await RefreshAsync(prior.Id, provider, ct);
                    if (refreshed.State is ChargeState.Pending or ChargeState.Settled) return refreshed;
                }
            }
            else if (State(session) != "awaiting_payment" || Number("SELECT price_idr FROM sessions WHERE id=$0", session) != amount)
                throw new InvalidOperationException("Charge does not match purchase");
            string id = Id();
            long created = Now, expires = created + 300;
            var charge = await provider.CreateAsync(new(id, amount, DateTimeOffset.FromUnixTimeSeconds(expires)), ct);
            Execute("""
                INSERT INTO payments(id,session_id,provider,external_id,amount_idr,qr_payload,state,created_at,expires_at,kind)
                VALUES($0,$1,$2,$3,$4,$5,'pending',$6,$7,$8)
                """, id, session, provider.Id, charge.ExternalId, amount, charge.QrPayload, created, expires, reprint ? "reprint" : "session");
            return PaymentById(id);
        }
        finally { creating.Release(); }
    }

    public async Task<Payment> RefreshAsync(string id, IPaymentProvider provider, CancellationToken ct = default)
    {
        var p = PaymentById(id);
        if (p.State != ChargeState.Pending) return p;
        if (Text("SELECT provider FROM payments WHERE id=$0", id) != provider.Id) throw new InvalidOperationException("Wrong provider");
        var state = await provider.StatusAsync(p.ExternalId, ct);
        if (state == ChargeState.Pending && Now >= p.Expires) state = ChargeState.Expired;
        if (state != ChargeState.Pending)
            Atomic(() =>
            {
                bool paid = state == ChargeState.Settled;
                if (Execute("UPDATE payments SET state=$1,settled_at=$2,qr_payload=NULL WHERE id=$0 AND state='pending'",
                        id, state.ToString().ToLowerInvariant(), paid ? Now : null) == 1 && paid && !p.Reprint)
                    MarkPaid(p.Session);
            });
        return PaymentById(id);
    }
}
