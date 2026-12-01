package tenanttest

import (
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// testRequestRepeats guards the claim of a request id a change's entry
// carries in a tenant's store, as the master's suite does in the master's:
// a second change of the same key, method and id within the window is a
// Conflict naming what the first made and changes nothing; another key is
// its own; past the window the id is free again.
func testRequestRepeats(e *env) {
	set := func(value, key, id string, at time.Time) error {
		a := e.audit()
		a.Time, a.KeyID, a.Object = at, key, "repeat.object-"+value
		a = a.WithDetails(master.DetailClientRequestID, id)
		return e.s.SetSetting(e.ctx, "repeat.test", value, a, nil)
	}
	e.ok("SetSetting, first", set("1", "K1234567890a", "req-a", T0))
	err := set("2", "K1234567890a", "req-a", T0.Add(time.Minute))
	var rep *master.RequestRepeated
	if fault.KindOf(err) != fault.Conflict || !errors.As(err, &rep) || rep.Result != "repeat.object-1" {
		e.Errorf("SetSetting, repeated: %v, want Conflict naming repeat.object-1", err)
	}
	if v, err := e.s.Setting(e.ctx, "repeat.test"); err != nil || v != "1" {
		e.Errorf("the repeated change was made: %q, %v", v, err)
	}
	if rc, ok := e.s.(master.RequestClaims); !ok {
		e.Errorf("the store reads no request claims")
	} else if r, err := rc.RequestClaim(e.ctx, "key:K1234567890a", "Test", "req-a", T0); err != nil || r != "repeat.object-1" {
		e.Errorf("RequestClaim = %q, %v; want repeat.object-1", r, err)
	}
	e.ok("SetSetting, another key", set("3", "K1234567890b", "req-a", T0.Add(time.Minute)))
	e.ok("SetSetting, past the window", set("4", "K1234567890a", "req-a", T0.Add(master.RequestRepeatWindow+time.Minute)))
}
