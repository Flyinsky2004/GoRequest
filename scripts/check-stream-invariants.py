#!/usr/bin/env python3
"""Executable bounded model checker for GoRequest stream.Log and protocolrun invariants.

GR52-prefixed IDs replay historical behavior. Current checks use GR65.
Standard library only. Does not touch network, filesystem, or user data.

Exit status contract (per GR52-I):
  - Exit 0 ONLY when EVERY declared check matches its declared expectation:
      * expect=HOLD:           0 counterexamples within the stated bounded scope
      * expect=COUNTEREXAMPLE: a concrete shortest counterexample IS found
  - Exit non-zero if ANY HOLD property finds a counterexample, if ANY expected
    COUNTEREXAMPLE disappears, or if an exploration hits an unexpected failure.

Finite model checking is bounded evidence; infinite-domain mathematical proofs
and uint64 boundary analyses live in docs/task-results/GR52-I.md.
"""

from __future__ import annotations

import argparse
from collections import deque
from dataclasses import dataclass, replace
import json
import sys
from typing import Callable, Iterable, List, Optional, Sequence, Set, Tuple

UINT64_MOD = 1 << 64
UINT64_MAX = UINT64_MOD - 1


@dataclass(frozen=True)
class CheckResult:
    inv_id: str
    title: str
    model: str
    expect: str  # "HOLD" or "COUNTEREXAMPLE"
    scope: str
    states_explored: int
    transitions_explored: int
    state_limit: int
    truncated_by_limit: bool
    counterexample: Optional[Tuple[str, ...]]
    violation_detail: str

    @property
    def matched_expectation(self) -> bool:
        if self.expect == "HOLD":
            return self.counterexample is None and not self.truncated_by_limit
        if self.expect == "COUNTEREXAMPLE":
            return self.counterexample is not None
        return False


def bfs_check(
    *,
    inv_id: str,
    title: str,
    model: str,
    expect: str,
    scope: str,
    initial_states: Sequence[Tuple[str, object]],
    step_fn: Callable[[object], Iterable[Tuple[str, object]]],
    predicate_fn: Callable[[object], Optional[str]],
    max_states: int,
) -> CheckResult:
    """Generic bounded BFS model checker returning shortest counterexample trace."""
    visited: Set[object] = set()
    queue: deque[Tuple[object, Tuple[str, ...]]] = deque()
    states_explored = 0
    transitions_explored = 0
    truncated = False

    for label, st in initial_states:
        if st in visited:
            continue
        if len(visited) >= max_states:
            truncated = True
            break
        visited.add(st)
        trace = (label,)
        states_explored += 1
        err = predicate_fn(st)
        if err is not None:
            return CheckResult(
                inv_id=inv_id,
                title=title,
                model=model,
                expect=expect,
                scope=scope,
                states_explored=states_explored,
                transitions_explored=transitions_explored,
                state_limit=max_states,
                truncated_by_limit=truncated,
                counterexample=trace,
                violation_detail=err,
            )
        queue.append((st, trace))

    while queue:
        state, trace = queue.popleft()
        for action, nxt in step_fn(state):
            transitions_explored += 1
            if nxt in visited:
                continue
            if len(visited) >= max_states:
                truncated = True
                continue
            visited.add(nxt)
            states_explored += 1
            nxt_trace = trace + (action,)
            err = predicate_fn(nxt)
            if err is not None:
                return CheckResult(
                    inv_id=inv_id,
                    title=title,
                    model=model,
                    expect=expect,
                    scope=scope,
                    states_explored=states_explored,
                    transitions_explored=transitions_explored,
                    state_limit=max_states,
                    truncated_by_limit=truncated,
                    counterexample=nxt_trace,
                    violation_detail=err,
                )
            queue.append((nxt, nxt_trace))

    return CheckResult(
        inv_id=inv_id,
        title=title,
        model=model,
        expect=expect,
        scope=scope,
        states_explored=states_explored,
        transitions_explored=transitions_explored,
        state_limit=max_states,
        truncated_by_limit=truncated,
        counterexample=None,
        violation_detail="",
    )


# ============================================================================
# Model A: Sequential internal/stream.Log
# ============================================================================

@dataclass(frozen=True)
class SeqEvent:
    seq: int
    orig_len: int
    post_redacted_len: int
    stored_len: int
    is_text: bool
    sensitive: bool
    truncated: bool


@dataclass(frozen=True)
class SeqLogState:
    capacity: int
    max_payload: int
    has_redactor: bool
    redact_mode: str  # "none" | "same" | "expand10" | "shrink1"
    events: Tuple[SeqEvent, ...]
    history_seqs: Tuple[int, ...]  # ghost history of all appended seqs (unbounded N)
    total_appends: int  # ghost natural-number count of Append calls
    next_seq: int  # uint64
    appended: int  # uint64
    overflowed: int  # uint64
    truncated_cnt: int  # uint64
    sensitive_cnt: int  # uint64
    last_overflow: int  # uint64
    max_ops: int


def seq_apply_redaction(
    state: SeqLogState,
    payload_len: int,
    is_text: bool,
    sensitive: bool,
    caller_truncated: bool,
) -> Tuple[int, bool, bool, int]:
    """Mirrors Log.applyRedactionLocked."""
    if not sensitive or not state.has_redactor:
        return payload_len, is_text, caller_truncated, 0
    if payload_len == 0:
        return 0, is_text, caller_truncated, 1
    if not is_text:
        # Binary masking. GR52 cleared the flag here; GR65 recomputes it below.
        return 3, True, False, 1
    if state.redact_mode == "expand10":
        return 10, True, caller_truncated, 1
    if state.redact_mode == "shrink1":
        return 1, True, caller_truncated, 1
    return payload_len, True, caller_truncated, 1


def seq_append(
    st: SeqLogState,
    payload_len: int,
    is_text: bool,
    sensitive: bool,
    caller_truncated: bool,
    *, historical: bool = False,
) -> SeqLogState:
    """GR65 reserves zero even on a zero-value Log or after uint64 wrap."""
    seq = st.next_seq if historical else (st.next_seq or 1)
    next_seq = (seq + 1) & UINT64_MAX
    appended = (st.appended + 1) & UINT64_MAX

    cur_len, cur_text, cur_trunc, sens_inc = seq_apply_redaction(
        st, payload_len, is_text, sensitive, caller_truncated
    )
    sensitive_cnt = (st.sensitive_cnt + sens_inc) & UINT64_MAX

    # Only the historical implementation can retain a stale input flag.
    trunc_inc = int(cur_len > st.max_payload)
    cur_trunc = bool(trunc_inc) or (historical and cur_trunc)
    stored_len = min(st.max_payload, cur_len)
    truncated_cnt = (st.truncated_cnt + trunc_inc) & UINT64_MAX

    ev = SeqEvent(
        seq=seq,
        orig_len=payload_len,
        post_redacted_len=cur_len,
        stored_len=stored_len,
        is_text=cur_text,
        sensitive=sensitive,
        truncated=cur_trunc,
    )
    new_events = st.events + (ev,)
    overflowed = st.overflowed
    last_overflow = st.last_overflow
    if len(new_events) > st.capacity:
        evicted = len(new_events) - st.capacity
        new_events = new_events[evicted : evicted + st.capacity]
        overflowed = (overflowed + evicted) & UINT64_MAX
        last_overflow = ev.seq

    return SeqLogState(
        capacity=st.capacity,
        max_payload=st.max_payload,
        has_redactor=st.has_redactor,
        redact_mode=st.redact_mode,
        events=new_events,
        history_seqs=st.history_seqs + (seq,),
        total_appends=st.total_appends + 1,
        next_seq=next_seq,
        appended=appended,
        overflowed=overflowed,
        truncated_cnt=truncated_cnt,
        sensitive_cnt=sensitive_cnt,
        last_overflow=last_overflow,
        max_ops=st.max_ops,
    )


def seq_snapshot_from(st: SeqLogState, after: int) -> Tuple[SeqEvent, ...]:
    """Mirrors Log.snapshotFrom."""
    start = 0
    while start < len(st.events) and st.events[start].seq <= after:
        start += 1
    return st.events[start:]


def seq_snapshot(st: SeqLogState) -> Tuple[SeqEvent, ...]:
    """Mirrors Log.Snapshot() -> snapshotFrom(0)."""
    return seq_snapshot_from(st, 0)


def seq_latest(st: SeqLogState) -> int:
    """Mirrors Log.Latest()."""
    if len(st.events) == 0:
        return 0
    return st.events[-1].seq


def check_i01_retention_and_conservation(max_states: int) -> CheckResult:
    inits = []
    for cap in (1, 2, 3):
        st = SeqLogState(
            capacity=cap,
            max_payload=4,
            has_redactor=True,
            redact_mode="same",
            events=(),
            history_seqs=(),
            total_appends=0,
            next_seq=1,
            appended=0,
            overflowed=0,
            truncated_cnt=0,
            sensitive_cnt=0,
            last_overflow=0,
            max_ops=8,
        )
        inits.append((f"Init(cap={cap},maxPayload=4,next=1)", st))

    def steps(st: SeqLogState) -> Iterable[Tuple[str, SeqLogState]]:
        if st.total_appends >= st.max_ops:
            return
        for plen, txt, sens in ((2, True, False), (6, True, True), (5, False, True)):
            yield (
                f"Append(len={plen},text={txt},sens={sens})",
                seq_append(st, plen, txt, sens, False),
            )

    def pred(st: SeqLogState) -> Optional[str]:
        n = st.total_appends
        c = st.capacity
        if not (0 <= len(st.events) <= c):
            return f"retained {len(st.events)} out of [0, {c}]"
        if len(st.events) != min(n, c):
            return f"retained {len(st.events)} != min({n}, {c})"
        if st.overflowed != max(0, n - c):
            return f"overflowed {st.overflowed} != max(0, {n}-{c})"
        if st.appended != len(st.events) + st.overflowed:
            return f"conservation broken: appended={st.appended} != {len(st.events)}+{st.overflowed}"
        want_suffix = st.history_seqs[-c:] if n > 0 else ()
        got_seqs = tuple(e.seq for e in st.events)
        if got_seqs != want_suffix:
            return f"retained seqs {got_seqs} != exact suffix {want_suffix}"
        return None

    return bfs_check(
        inv_id="I-01",
        title="stream.Log bounded ring retention, exact suffix & conservation (N < 2^64)",
        model="Sequential stream.Log",
        expect="HOLD",
        scope="cap in {1,2,3}, maxOps=8, payloads in {(2,T,F),(6,T,T),(5,F,T)}, next_init=1",
        initial_states=inits,
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i02_sequence_contiguity_and_counters(max_states: int) -> CheckResult:
    inits = []
    for cap in (1, 2, 3):
        st = SeqLogState(
            capacity=cap,
            max_payload=4,
            has_redactor=True,
            redact_mode="same",
            events=(),
            history_seqs=(),
            total_appends=0,
            next_seq=1,
            appended=0,
            overflowed=0,
            truncated_cnt=0,
            sensitive_cnt=0,
            last_overflow=0,
            max_ops=7,
        )
        inits.append((f"Init(cap={cap},next=1)", st))

    def steps(st: SeqLogState) -> Iterable[Tuple[str, SeqLogState]]:
        if st.total_appends >= st.max_ops:
            return
        for plen, txt, sens in ((2, True, False), (6, True, False), (2, True, True)):
            yield (
                f"Append(len={plen},text={txt},sens={sens})",
                seq_append(st, plen, txt, sens, False),
            )

    def pred(st: SeqLogState) -> Optional[str]:
        if st.next_seq != ((st.appended + 1) & UINT64_MAX):
            return f"next={st.next_seq} != 1 + appended={st.appended}"
        for i, ev in enumerate(st.events):
            want_seq = 1 + st.overflowed + i
            if ev.seq != want_seq:
                return f"events[{i}].Seq={ev.seq} != 1+overflowed+i={want_seq}"
        for i in range(len(st.events) - 1):
            if st.events[i + 1].seq != st.events[i].seq + 1:
                return f"non-contiguous seq at {i}: {st.events[i].seq}, {st.events[i+1].seq}"
        if st.truncated_cnt > st.appended or st.sensitive_cnt > st.appended or st.overflowed > st.appended:
            return "counter dominance violated"
        if (st.overflowed == 0) != (st.last_overflow == 0):
            return f"lastOverflow sentinel mismatch: overflowed={st.overflowed}, lastOverflow={st.last_overflow}"
        if st.overflowed > 0 and st.last_overflow != st.events[-1].seq:
            return f"lastOverflow={st.last_overflow} != newest={st.events[-1].seq}"
        return None

    return bfs_check(
        inv_id="I-02",
        title="stream.Log sequence contiguity, counter dominance & LastOverflow sentinel (N < 2^64)",
        model="Sequential stream.Log",
        expect="HOLD",
        scope="cap in {1,2,3}, maxOps=7, next_init=1",
        initial_states=inits,
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i02_uint64_wrap_boundary(max_states: int) -> CheckResult:
    """Starts at a synthetic near-wrap state (next = 2^64 - 2, cap = 2)
    representing 2^64 - 3 prior appends, then explores up to 4 more."""
    near_max = UINT64_MAX - 1  # 2^64 - 2
    cap = 2
    prior_events = (
        SeqEvent(seq=near_max - 2, orig_len=1, post_redacted_len=1, stored_len=1, is_text=True, sensitive=False, truncated=False),
        SeqEvent(seq=near_max - 1, orig_len=1, post_redacted_len=1, stored_len=1, is_text=True, sensitive=False, truncated=False),
    )
    init = SeqLogState(
        capacity=cap,
        max_payload=4,
        has_redactor=False,
        redact_mode="none",
        events=prior_events,
        history_seqs=(near_max - 2, near_max - 1),
        total_appends=0,
        next_seq=near_max,
        appended=near_max - 1,
        overflowed=near_max - 1 - cap,
        truncated_cnt=0,
        sensitive_cnt=0,
        last_overflow=near_max - 1,
        max_ops=4,
    )

    def steps(st: SeqLogState) -> Iterable[Tuple[str, SeqLogState]]:
        if st.total_appends >= st.max_ops:
            return
        yield ("Append(len=1)", seq_append(st, 1, True, False, False))

    def pred(st: SeqLogState) -> Optional[str]:
        # Modular conservation ALWAYS holds:
        if st.appended != ((len(st.events) + st.overflowed) & UINT64_MAX):
            return "modular conservation failed"
        # Check strict uint64 monotonicity & non-zero lastOverflow sentinel on eviction:
        for i in range(len(st.events) - 1):
            if not (st.events[i].seq < st.events[i + 1].seq):
                return (
                    f"uint64 wrap broke strict Seq order: events={[e.seq for e in st.events]}, "
                    f"lastOverflow={st.last_overflow}, appended={st.appended}"
                )
        if st.overflowed > 0 and st.last_overflow == 0:
            return f"uint64 wrap reset lastOverflow=0 while overflowed={st.overflowed}"
        return None

    return bfs_check(
        inv_id="I-02-u64",
        title="stream.Log uint64 wraparound breaks strict Seq monotonicity even with zero reserved",
        model="Sequential stream.Log (near uint64 max)",
        expect="COUNTEREXAMPLE",
        scope="cap=2, synthetic start next=2^64-2, up to 4 appends",
        initial_states=[(f"Init(cap=2,next=2^64-2)", init)],
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i03_first_append_cursor_zero(max_states: int) -> CheckResult:
    """Checks Snapshot()/SnapshotSince(0)/Latest() contract against historical 0-based Seq."""
    inits = []
    for cap in (1, 2, 3):
        st = SeqLogState(
            capacity=cap,
            max_payload=4,
            has_redactor=False,
            redact_mode="none",
            events=(),
            history_seqs=(),
            total_appends=0,
            next_seq=0,
            appended=0,
            overflowed=0,
            truncated_cnt=0,
            sensitive_cnt=0,
            last_overflow=0,
            max_ops=4,
        )
        inits.append((f"Init(cap={cap},next=0)", st))

    def steps(st: SeqLogState) -> Iterable[Tuple[str, SeqLogState]]:
        if st.total_appends >= st.max_ops:
            return
        yield ("Append(len=1)", seq_append(st, 1, True, False, False, historical=True))

    def pred(st: SeqLogState) -> Optional[str]:
        snap = seq_snapshot(st)
        since0 = seq_snapshot_from(st, 0)
        latest = seq_latest(st)
        if len(snap) != len(st.events):
            return (
                f"Snapshot() dropped Seq=0: len(Snapshot())={len(snap)} != Stats().Retained={len(st.events)}, "
                f"len(SnapshotSince(0))={len(since0)}, Latest()={latest}, "
                f"retained_seqs={[e.seq for e in st.events]}"
            )
        if st.appended > 0 and latest == 0:
            return f"Latest()=0 after appended={st.appended} (indistinguishable from empty log)"
        return None

    return bfs_check(
        inv_id="GR52-I-03",
        title="stream.Log first Append (Seq=0) dropped by Snapshot()/SnapshotSince(0) & collides with Latest()==0",
        model="Sequential stream.Log",
        expect="COUNTEREXAMPLE",
        scope="cap in {1,2,3}, maxOps=4, next_init=0 (GR52 stream.go:234,256,364,376,388)",
        initial_states=inits,
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i03_one_based(max_states: int) -> CheckResult:
    """Both constructors must issue sequence 1 first."""
    inits = []
    for cap in (1, 2, 3):
        st = SeqLogState(
            capacity=cap,
            max_payload=4,
            has_redactor=False,
            redact_mode="none",
            events=(),
            history_seqs=(),
            total_appends=0,
            next_seq=1,
            appended=0,
            overflowed=0,
            truncated_cnt=0,
            sensitive_cnt=0,
            last_overflow=0,
            max_ops=6,
        )
        inits.append((f"NewLog(cap={cap},next=1)", st))
        inits.append((f"ZeroValue(cap={cap},next=0)", replace(st, next_seq=0)))

    def steps(st: SeqLogState) -> Iterable[Tuple[str, SeqLogState]]:
        if st.total_appends >= st.max_ops:
            return
        yield ("Append(len=1)", seq_append(st, 1, True, False, False))

    def pred(st: SeqLogState) -> Optional[str]:
        snap = seq_snapshot(st)
        if len(snap) != len(st.events):
            return f"Snapshot() len={len(snap)} != retained={len(st.events)}"
        if seq_latest(st) != st.appended:
            return f"Latest() sentinel broken: appended={st.appended}, latest={seq_latest(st)}"
        # For every cursor cur in [0..next_seq], SnapshotSince(cur) equals retained events with seq > cur
        for cur in range(0, st.next_seq + 1):
            got = seq_snapshot_from(st, cur)
            want = tuple(e for e in st.events if e.seq > cur)
            if got != want:
                return f"SnapshotSince({cur}) mismatch"
        return None

    return bfs_check(
        inv_id="I-03",
        title="One-based Snapshot()/SnapshotSince(0)/Latest() contract",
        model="Sequential stream.Log",
        expect="HOLD",
        scope="cap in {1,2,3}, maxOps=6, next_init in {0,1} (scaled capacity)",
        initial_states=inits,
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i05_truncation_and_redaction(max_states: int) -> Tuple[CheckResult, ...]:
    # I-05a: stale caller flag, historically retained for small payloads
    init_a = SeqLogState(
        capacity=2,
        max_payload=4,
        has_redactor=False,
        redact_mode="none",
        events=(),
        history_seqs=(),
        total_appends=0,
        next_seq=1,
        appended=0,
        overflowed=0,
        truncated_cnt=0,
        sensitive_cnt=0,
        last_overflow=0,
        max_ops=2,
    )

    def steps_a(st: SeqLogState, historical: bool = False) -> Iterable[Tuple[str, SeqLogState]]:
        if st.total_appends >= st.max_ops:
            return
        for caller_trunc in (False, True):
            yield (
                f"Append(len=2,text=True,sens=False,callerTruncated={caller_trunc})",
                seq_append(st, 2, True, False, caller_trunc, historical=historical),
            )

    def pred_a(st: SeqLogState) -> Optional[str]:
        marked = sum(1 for e in st.events if e.truncated)
        if marked > st.truncated_cnt:
            return (
                f"retained events with Truncated=True ({marked}) > Stats().Truncated ({st.truncated_cnt}); "
                f"events={st.events}"
            )
        return None

    old_a = bfs_check(
        inv_id="GR52-I-05a",
        title="stream.Log does not clear caller-supplied ev.Truncated=true when len <= MaxPayloadBytes",
        model="Sequential stream.Log",
        expect="COUNTEREXAMPLE",
        scope="cap=2, maxPayload=4, no redactor, callerTruncated in {False, True}",
        initial_states=[("Init(cap=2,maxPayload=4)", replace(init_a, next_seq=0))],
        step_fn=lambda st: steps_a(st, historical=True),
        predicate_fn=pred_a,
        max_states=max_states,
    )
    res_a = bfs_check(
        inv_id="I-05a",
        title="Stale Truncated inputs cannot inflate retained truncation flags",
        model="Sequential stream.Log",
        expect="HOLD",
        scope=old_a.scope,
        initial_states=[("NewLog(cap=2,maxPayload=4)", init_a)],
        step_fn=steps_a,
        predicate_fn=pred_a,
        max_states=max_states,
    )

    # I-05b: distinguishes the original-byte assumption (ev.Truncated == (PayloadLen > MaxPayloadBytes))
    # from the implementation's actual post-redaction bound contract.
    # Does NOT presuppose a product bug: documents the exact divergence between those two specs.
    inits_b = [
        (
            "Init(cap=2,maxPayload=4,redact=expand10)",
            SeqLogState(2, 4, True, "expand10", (), (), 0, 1, 0, 0, 0, 0, 0, 2),
        ),
        (
            "Init(cap=2,maxPayload=2,redact=same)",
            SeqLogState(2, 2, True, "same", (), (), 0, 1, 0, 0, 0, 0, 0, 2),
        ),
    ]

    def steps_b(st: SeqLogState) -> Iterable[Tuple[str, SeqLogState]]:
        if st.total_appends >= st.max_ops:
            return
        for plen, txt, sens in ((2, True, True), (1, False, True), (2, True, False)):
            yield (
                f"Append(origLen={plen},isText={txt},sensitive={sens})",
                seq_append(st, plen, txt, sens, False),
            )

    def pred_b(st: SeqLogState) -> Optional[str]:
        for ev in st.events:
            if ev.truncated != (ev.orig_len > st.max_payload):
                return (
                    f"original-byte assumption (PayloadLen={ev.orig_len} > MaxPayloadBytes={st.max_payload}) "
                    f"diverges from actual post-redaction contract: post_redacted_len={ev.post_redacted_len}, "
                    f"ev.Truncated={ev.truncated}, stored_len={ev.stored_len}, Stats.Truncated={st.truncated_cnt}"
                )
        return None

    res_b = bfs_check(
        inv_id="I-05b",
        title="Original-byte assumption (Truncated == (PayloadLen > Max)) diverges from actual post-redaction truncation contract",
        model="Sequential stream.Log",
        expect="COUNTEREXAMPLE",
        scope="maxPayload in {2,4}, redactor in {expand10, same (binary mask '***')}, callerTruncated=False, maxOps=2",
        initial_states=inits_b,
        step_fn=steps_b,
        predicate_fn=pred_b,
        max_states=max_states,
    )

    # I-05c: stored ring payload bound ALWAYS holds (len(ev.Payload) <= MaxPayloadBytes)
    inits_c = [
        (
            f"Init(cap=2,maxPayload={mp},redact={rm})",
            SeqLogState(2, mp, rm != "none", rm, (), (), 0, 1, 0, 0, 0, 0, 0, 4),
        )
        for mp in (1, 2, 4)
        for rm in ("none", "same", "expand10", "shrink1")
    ]

    def steps_c(st: SeqLogState) -> Iterable[Tuple[str, SeqLogState]]:
        if st.total_appends >= st.max_ops:
            return
        for plen, txt, sens in ((0, True, False), (1, False, True), (2, True, True), (8, True, False)):
            for flag in (False, True):
                yield (
                    f"Append(origLen={plen},isText={txt},sens={sens},callerTruncated={flag})",
                    seq_append(st, plen, txt, sens, flag),
                )

    def pred_c(st: SeqLogState) -> Optional[str]:
        for ev in st.events:
            if ev.stored_len != min(ev.post_redacted_len, st.max_payload):
                return f"wrong stored payload length {ev.stored_len} for {ev}"
            # sanitizeFrom redacts the retained preview again, on a copy.
            size = ev.stored_len
            if size and st.has_redactor:
                size, _, _, _ = seq_apply_redaction(st, size, ev.is_text, True, ev.truncated)
            preview = min(size, st.max_payload)
            if preview > st.max_payload:
                return f"sanitized payload {preview} > max_payload {st.max_payload}"
        return None

    res_c = bfs_check(
        inv_id="I-05c",
        title="Retained and sanitized previews respect EffectiveMaxPayloadBytes()",
        model="Sequential stream.Log",
        expect="HOLD",
        scope="cap=2, maxPayload in {1,2,4}, redactor in {none,same,expand10,shrink1}, maxOps=4",
        initial_states=inits_c,
        step_fn=steps_c,
        predicate_fn=pred_c,
        max_states=max_states,
    )

    # I-05d: recompute after redaction regardless of input flag.
    def pred_d(st: SeqLogState) -> Optional[str]:
        for ev in st.events:
            want_trunc = ev.post_redacted_len > st.max_payload
            if ev.truncated != want_trunc:
                return (
                    f"post-redaction contract violated: ev.Truncated={ev.truncated} != "
                    f"(post_redacted_len={ev.post_redacted_len} > max={st.max_payload})"
                )
        return None

    res_d = bfs_check(
        inv_id="I-05d",
        title="Actual post-redaction truncation contract (ev.Truncated == (postRedactedLen > Max)) holds for either input flag",
        model="Sequential stream.Log",
        expect="HOLD",
        scope="cap=2, maxPayload in {1,2,4}, redactor in {none,same,expand10,shrink1}, callerTruncated in {False,True}, maxOps=4",
        initial_states=inits_c,
        step_fn=steps_c,
        predicate_fn=pred_d,
        max_states=max_states,
    )
    return old_a, res_a, res_b, res_c, res_d


# ============================================================================
# Model A2: Subscribe / stop() identity model
# ============================================================================

@dataclass(frozen=True)
class SubTableState:
    # Each entry identifies both the registration and its channel.
    subs: Tuple[Tuple[int, str], ...]
    # (registration, channel, number of stop calls)
    handles: Tuple[Tuple[int, str, int], ...]
    next_handle: int
    ops: int


def check_i06_subscribe_stop_idempotency(max_states: int, historical: bool = False) -> CheckResult:
    init = SubTableState(subs=(), handles=(), next_handle=1, ops=0)

    def steps(st: SubTableState) -> Iterable[Tuple[str, SubTableState]]:
        if st.ops >= 5:
            return
        # Subscribe on chA (and optionally chB)
        if st.next_handle <= 3:
            for ch in ("chA", "chB"):
                h = st.next_handle
                yield (
                    f"h{h}=Subscribe({ch})",
                    SubTableState(
                        subs=st.subs + ((h, ch),),
                        handles=st.handles + ((h, ch, 0),),
                        next_handle=h + 1,
                        ops=st.ops + 1,
                    ),
                )
        # Call any handle's stop()
        for idx, (h, ch, cnt) in enumerate(st.handles):
            if cnt >= 2:
                continue
            new_subs = list(st.subs)
            for i, (reg, s_ch) in enumerate(new_subs):
                matches = s_ch == ch if historical else reg == h
                if matches:
                    del new_subs[i]
                    break
            new_handles = list(st.handles)
            new_handles[idx] = (h, ch, cnt + 1)
            yield (
                f"stop(h{h})[call#{cnt+1}]",
                SubTableState(
                    subs=tuple(new_subs),
                    handles=tuple(new_handles),
                    next_handle=st.next_handle,
                    ops=st.ops + 1,
                ),
            )

    def pred(st: SubTableState) -> Optional[str]:
        active = tuple((h, ch) for h, ch, cnt in st.handles if cnt == 0)
        # GR52 compared channel multiplicities; GR65 checks registration identity too.
        if historical and sorted(ch for _, ch in active) == sorted(ch for _, ch in st.subs):
            return None
        if st.subs != active:
            return f"active registrations {active} != subscriber slice {st.subs}"
        return None

    return bfs_check(
        inv_id="GR52-I-06" if historical else "I-06",
        title="Repeated stop removes only its own registration",
        model="Channel equality (historical)" if historical else "Registration identity",
        expect="COUNTEREXAMPLE" if historical else "HOLD",
        scope="channels in {chA, chB}, up to 3 handles, up to 2 stop() calls per handle, maxOps=5",
        initial_states=[("Init(subs=[])", init)],
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


# ============================================================================
# Historical model B: GR52 concurrent two-lock stream.Log (stream.go:251-279, 328-361, 402-414)
# Explicitly models l.mu and l.subMu as TWO SEPARATE LOCKS with explicit PCs
# and real held-lock intermediate states (never collapsing two locks into one step).
# ============================================================================

@dataclass(frozen=True)
class AppenderThread:
    tid: str
    # Fine-grained PCs matching stream.go:252-278 & 329-339:
    # IDLE -> HOLD_MU -> AFTER_MU -> HOLD_SUBMU -> (HOLD_SUBMU_AND_MU -> AFTER_DROP_MU) -> DONE
    pc: str
    seq: Optional[int]


@dataclass(frozen=True)
class TwoLockLogState:
    mu_owner: Optional[str]
    submu_owner: Optional[str]
    capacity: int
    next_seq: int
    appended: int
    overflowed: int
    drops: int
    events: Tuple[int, ...]  # stored seqs
    sub_registered: bool
    sub_cap: int
    sub_queue: Tuple[int, ...]
    threads: Tuple[AppenderThread, ...]
    # Observer snapshot captured at an atomic l.mu read (Stats): (appended, drops, sub_delivered)
    observed: Optional[Tuple[int, int, int]]


def two_lock_step(st: TwoLockLogState, allow_observer: bool) -> Iterable[Tuple[str, TwoLockLogState]]:
    for idx, th in enumerate(st.threads):
        if th.pc == "IDLE" and st.mu_owner is None:
            # Acquire l.mu (stream.go:252)
            new_threads = list(st.threads)
            new_threads[idx] = AppenderThread(th.tid, "HOLD_MU", None)
            yield (
                f"{th.tid}:lock(mu)",
                TwoLockLogState(
                    mu_owner=th.tid,
                    submu_owner=st.submu_owner,
                    capacity=st.capacity,
                    next_seq=st.next_seq,
                    appended=st.appended,
                    overflowed=st.overflowed,
                    drops=st.drops,
                    events=st.events,
                    sub_registered=st.sub_registered,
                    sub_cap=st.sub_cap,
                    sub_queue=st.sub_queue,
                    threads=tuple(new_threads),
                    observed=st.observed,
                ),
            )
        elif th.pc == "HOLD_MU" and st.mu_owner == th.tid:
            # Commit seq/ring/appended and release l.mu (stream.go:256-275)
            seq = st.next_seq
            new_events = st.events + (seq,)
            new_overflow = st.overflowed
            if len(new_events) > st.capacity:
                evicted = len(new_events) - st.capacity
                new_events = new_events[evicted : evicted + st.capacity]
                new_overflow += evicted
            new_threads = list(st.threads)
            new_threads[idx] = AppenderThread(th.tid, "AFTER_MU", seq)
            yield (
                f"{th.tid}:commit(Seq={seq})+unlock(mu)",
                TwoLockLogState(
                    mu_owner=None,
                    submu_owner=st.submu_owner,
                    capacity=st.capacity,
                    next_seq=st.next_seq + 1,
                    appended=st.appended + 1,
                    overflowed=new_overflow,
                    drops=st.drops,
                    events=new_events,
                    sub_registered=st.sub_registered,
                    sub_cap=st.sub_cap,
                    sub_queue=st.sub_queue,
                    threads=tuple(new_threads),
                    observed=st.observed,
                ),
            )
        elif th.pc == "AFTER_MU" and st.submu_owner is None:
            # Enter notify(ev): acquire l.subMu (stream.go:329)
            new_threads = list(st.threads)
            new_threads[idx] = AppenderThread(th.tid, "HOLD_SUBMU", th.seq)
            yield (
                f"{th.tid}:lock(subMu)",
                TwoLockLogState(
                    mu_owner=st.mu_owner,
                    submu_owner=th.tid,
                    capacity=st.capacity,
                    next_seq=st.next_seq,
                    appended=st.appended,
                    overflowed=st.overflowed,
                    drops=st.drops,
                    events=st.events,
                    sub_registered=st.sub_registered,
                    sub_cap=st.sub_cap,
                    sub_queue=st.sub_queue,
                    threads=tuple(new_threads),
                    observed=st.observed,
                ),
            )
        elif th.pc == "HOLD_SUBMU" and st.submu_owner == th.tid:
            assert th.seq is not None
            if st.sub_registered and len(st.sub_queue) < st.sub_cap:
                # Non-blocking send succeeds; unlock subMu (stream.go:333,330)
                new_threads = list(st.threads)
                new_threads[idx] = AppenderThread(th.tid, "DONE", th.seq)
                yield (
                    f"{th.tid}:send(ch<-Seq={th.seq})+unlock(subMu)",
                    TwoLockLogState(
                        mu_owner=st.mu_owner,
                        submu_owner=None,
                        capacity=st.capacity,
                        next_seq=st.next_seq,
                        appended=st.appended,
                        overflowed=st.overflowed,
                        drops=st.drops,
                        events=st.events,
                        sub_registered=st.sub_registered,
                        sub_cap=st.sub_cap,
                        sub_queue=st.sub_queue + (th.seq,),
                        threads=tuple(new_threads),
                        observed=st.observed,
                    ),
                )
            elif st.sub_registered and len(st.sub_queue) >= st.sub_cap:
                # Default branch: acquire l.mu WHILE holding l.subMu (stream.go:335)
                if st.mu_owner is None:
                    new_threads = list(st.threads)
                    new_threads[idx] = AppenderThread(th.tid, "HOLD_SUBMU_AND_MU", th.seq)
                    yield (
                        f"{th.tid}:full->lock(mu)[holding subMu]",
                        TwoLockLogState(
                            mu_owner=th.tid,
                            submu_owner=st.submu_owner,
                            capacity=st.capacity,
                            next_seq=st.next_seq,
                            appended=st.appended,
                            overflowed=st.overflowed,
                            drops=st.drops,
                            events=st.events,
                            sub_registered=st.sub_registered,
                            sub_cap=st.sub_cap,
                            sub_queue=st.sub_queue,
                            threads=tuple(new_threads),
                            observed=st.observed,
                        ),
                    )
            else:
                new_threads = list(st.threads)
                new_threads[idx] = AppenderThread(th.tid, "DONE", th.seq)
                yield (
                    f"{th.tid}:unlock(subMu)",
                    TwoLockLogState(
                        mu_owner=st.mu_owner,
                        submu_owner=None,
                        capacity=st.capacity,
                        next_seq=st.next_seq,
                        appended=st.appended,
                        overflowed=st.overflowed,
                        drops=st.drops,
                        events=st.events,
                        sub_registered=st.sub_registered,
                        sub_cap=st.sub_cap,
                        sub_queue=st.sub_queue,
                        threads=tuple(new_threads),
                        observed=st.observed,
                    ),
                )
        elif th.pc == "HOLD_SUBMU_AND_MU" and st.submu_owner == th.tid and st.mu_owner == th.tid:
            # Increment subscriberDrops and unlock l.mu (stream.go:336-337), still holding subMu
            new_threads = list(st.threads)
            new_threads[idx] = AppenderThread(th.tid, "AFTER_DROP_MU", th.seq)
            yield (
                f"{th.tid}:drops+++unlock(mu)[still holding subMu]",
                TwoLockLogState(
                    mu_owner=None,
                    submu_owner=st.submu_owner,
                    capacity=st.capacity,
                    next_seq=st.next_seq,
                    appended=st.appended,
                    overflowed=st.overflowed,
                    drops=st.drops + 1,
                    events=st.events,
                    sub_registered=st.sub_registered,
                    sub_cap=st.sub_cap,
                    sub_queue=st.sub_queue,
                    threads=tuple(new_threads),
                    observed=st.observed,
                ),
            )
        elif th.pc == "AFTER_DROP_MU" and st.submu_owner == th.tid:
            # Unlock l.subMu (stream.go:330 defer)
            new_threads = list(st.threads)
            new_threads[idx] = AppenderThread(th.tid, "DONE", th.seq)
            yield (
                f"{th.tid}:unlock(subMu)",
                TwoLockLogState(
                    mu_owner=st.mu_owner,
                    submu_owner=None,
                    capacity=st.capacity,
                    next_seq=st.next_seq,
                    appended=st.appended,
                    overflowed=st.overflowed,
                    drops=st.drops,
                    events=st.events,
                    sub_registered=st.sub_registered,
                    sub_cap=st.sub_cap,
                    sub_queue=st.sub_queue,
                    threads=tuple(new_threads),
                    observed=st.observed,
                ),
            )

    if allow_observer and st.mu_owner is None and st.observed is None:
        # Observer calls Stats() under l.mu (stream.go:402-414)
        yield (
            f"Obs:Stats(appended={st.appended},drops={st.drops},chLen={len(st.sub_queue)})",
            TwoLockLogState(
                mu_owner=st.mu_owner,
                submu_owner=st.submu_owner,
                capacity=st.capacity,
                next_seq=st.next_seq,
                appended=st.appended,
                overflowed=st.overflowed,
                drops=st.drops,
                events=st.events,
                sub_registered=st.sub_registered,
                sub_cap=st.sub_cap,
                sub_queue=st.sub_queue,
                threads=st.threads,
                observed=(st.appended, st.drops, len(st.sub_queue)),
            ),
        )


def check_i04_history_and_frame_delivery(max_states: int) -> Tuple[CheckResult, ...]:
    # I-04a: Out-of-order subscriber delivery under 2 concurrent Appenders
    init_a = TwoLockLogState(
        mu_owner=None,
        submu_owner=None,
        capacity=4,
        next_seq=0,
        appended=0,
        overflowed=0,
        drops=0,
        events=(),
        sub_registered=True,
        sub_cap=2,
        sub_queue=(),
        threads=(
            AppenderThread("T1", "IDLE", None),
            AppenderThread("T2", "IDLE", None),
        ),
        observed=None,
    )

    def pred_a(st: TwoLockLogState) -> Optional[str]:
        for i in range(len(st.sub_queue) - 1):
            if st.sub_queue[i] >= st.sub_queue[i + 1]:
                return f"subscriber received out-of-order Seqs: {list(st.sub_queue)}"
        return None

    res_a = bfs_check(
        inv_id="GR52-I-04a",
        title="Two-lock Append (mu then subMu) delivers non-monotonic Seqs to subscriber under 2 concurrent appenders",
        model="Concurrent Two-Lock stream.Log",
        expect="COUNTEREXAMPLE",
        scope="2 concurrent Appenders (T1, T2), 1 subscriber (cap=2), fine-grained mu/subMu states",
        initial_states=[("Init(T1,T2,subCap=2)", init_a)],
        step_fn=lambda st: two_lock_step(st, allow_observer=False),
        predicate_fn=pred_a,
        max_states=max_states,
    )

    # I-04b: Non-atomic Appended vs (delivered + SubscriberDrops) observation gap
    init_b = TwoLockLogState(
        mu_owner=None,
        submu_owner=None,
        capacity=4,
        next_seq=0,
        appended=0,
        overflowed=0,
        drops=0,
        events=(),
        sub_registered=True,
        sub_cap=0,  # unbuffered channel (as in stream_test.go:78)
        sub_queue=(),
        threads=(AppenderThread("T1", "IDLE", None),),
        observed=None,
    )

    def pred_b(st: TwoLockLogState) -> Optional[str]:
        if st.observed is not None:
            app, drp, dlv = st.observed
            if dlv + drp != app:
                return f"Stats() observed Appended={app} while delivered({dlv})+SubscriberDrops({drp})={dlv+drp}"
        return None

    res_b = bfs_check(
        inv_id="GR52-I-04b",
        title="Two-lock Append exposes transient Stats() gap where Appended > delivered + SubscriberDrops",
        model="Concurrent Two-Lock stream.Log",
        expect="COUNTEREXAMPLE",
        scope="1 Appender (T1), 1 pre-registered subscriber (cap=0), 1 concurrent Stats() observer",
        initial_states=[("Init(T1,subCap=0,Obs)", init_b)],
        step_fn=lambda st: two_lock_step(st, allow_observer=True),
        predicate_fn=pred_b,
        max_states=max_states,
    )

    # I-04c: Quiescent conservation AND deadlock-freedom across 2 concurrent appenders + 1 subscriber
    def pred_c(st: TwoLockLogState) -> Optional[str]:
        all_done = all(t.pc == "DONE" for t in st.threads)
        if all_done:
            if st.mu_owner is not None or st.submu_owner is not None:
                return "lock leaked at quiescent state"
            if len(st.sub_queue) + st.drops != st.appended:
                return (
                    f"quiescent delivery conservation broken: delivered={len(st.sub_queue)} + "
                    f"drops={st.drops} != appended={st.appended}"
                )
        else:
            if not list(two_lock_step(st, allow_observer=False)):
                return f"deadlock reached at state {st}"
        return None

    inits_c = [
        (
            f"Init(T1,T2,subCap={sc})",
            TwoLockLogState(
                None,
                None,
                2,
                0,
                0,
                0,
                0,
                (),
                True,
                sc,
                (),
                (AppenderThread("T1", "IDLE", None), AppenderThread("T2", "IDLE", None)),
                None,
            ),
        )
        for sc in (0, 1, 2)
    ]
    res_c = bfs_check(
        inv_id="GR52-I-04c",
        title="Two-lock stream.Log deadlock-free (open ch, terminating non-reentrant Redact) & quiescent global delivery+drops==Appended (exact 1 unchanged reg)",
        model="Concurrent Two-Lock stream.Log",
        expect="HOLD",
        scope="2 concurrent Appenders, exact 1 pre-registered open non-nil subscriber unchanged throughout (cap in {0,1,2}), log cap=2, terminating non-reentrant Redact",
        initial_states=inits_c,
        step_fn=lambda st: two_lock_step(st, allow_observer=False),
        predicate_fn=pred_c,
        max_states=max_states,
    )

    # I-04d: FrameHandler Latest() seq misattribution (websocket/session.go:422-447 + protocolrun/websocket_transport.go:71-74)
    @dataclass(frozen=True)
    class FrameLatestState:
        next_seq: int
        latest_seq: int
        read_pc: str  # "RECV" | "CALLBACK" | "DONE"
        read_event_seq: Optional[int]
        stamped_msg_seq: Optional[int]
        send_pc: str  # "SEND" | "DONE"
        send_event_seq: Optional[int]

    init_d = FrameLatestState(
        next_seq=2,  # after Seq 0 (connecting) and Seq 1 (open)
        latest_seq=1,
        read_pc="RECV",
        read_event_seq=None,
        stamped_msg_seq=None,
        send_pc="SEND",
        send_event_seq=None,
    )

    def steps_d(st: FrameLatestState, with_seq: bool = False) -> Iterable[Tuple[str, FrameLatestState]]:
        if st.read_pc == "RECV":
            seq = st.next_seq
            yield (
                f"ReadPump:log.Append(KindReceive)->Seq={seq}",
                FrameLatestState(seq + 1, seq, "CALLBACK", seq, None, st.send_pc, st.send_event_seq),
            )
        elif st.read_pc == "CALLBACK":
            yield (
                (f"ReadPump:FrameHandlerWithSeq({st.read_event_seq})" if with_seq
                 else f"ReadPump:FrameHandler->Events().Latest()={st.latest_seq}"),
                FrameLatestState(
                    st.next_seq,
                    st.latest_seq,
                    "DONE",
                    st.read_event_seq,
                    st.read_event_seq if with_seq else st.latest_seq,
                    st.send_pc,
                    st.send_event_seq,
                ),
            )
        if st.send_pc == "SEND":
            seq = st.next_seq
            yield (
                f"Caller:log.Append(KindSend)->Seq={seq}",
                FrameLatestState(seq + 1, seq, st.read_pc, st.read_event_seq, st.stamped_msg_seq, "DONE", seq),
            )

    def pred_d(st: FrameLatestState) -> Optional[str]:
        if st.read_pc == "DONE" and st.stamped_msg_seq != st.read_event_seq:
            return (
                f"FrameHandler stamped Message.Seq={st.stamped_msg_seq} (from concurrent Send Seq={st.send_event_seq}) "
                f"instead of inbound Receive event Seq={st.read_event_seq}"
            )
        return None

    res_d = bfs_check(
        inv_id="GR52-I-04d",
        title="WebSocketTransport/Subscription FrameHandler reading Events().Latest() can misattribute concurrent Send Seq",
        model="Concurrent Session ReadPump + Caller Send",
        expect="COUNTEREXAMPLE",
        scope="1 ReadPump inbound frame + 1 concurrent Caller Send on shared stream.Log (next_seq=2)",
        initial_states=[("Init(next_seq=2,latest=1)", init_d)],
        step_fn=steps_d,
        predicate_fn=pred_d,
        max_states=max_states,
    )

    current_d = bfs_check(
        inv_id="I-04d",
        title="FrameHandlerWithSeq keeps the receive event sequence across a concurrent send",
        model="Session read pump + GraphQL subscription (excludes legacy protocolrun)",
        expect="HOLD",
        scope="one receive and one send after connecting and open",
        initial_states=[("Init(next_seq=3,latest=2)", replace(init_d, next_seq=3, latest_seq=2))],
        step_fn=lambda st: steps_d(st, with_seq=True),
        predicate_fn=pred_d,
        max_states=max_states,
    )

    # I-04e: historical split commit vs current single critical section.
    @dataclass(frozen=True)
    class SubSnapState:
        app_pc: str  # "IDLE" | "AFTER_MU" | "DONE"
        cons_pc: str  # "IDLE" | "SUBSCRIBED" | "DONE"
        events: Tuple[int, ...]
        sub_registered: bool
        snap_seen: Tuple[int, ...]
        ch_seen: Tuple[int, ...]

    init_e = SubSnapState("IDLE", "IDLE", (0,), False, (), ())  # Seq=0 already present; next append is Seq=1

    def steps_e(st: SubSnapState, single_lock: bool = False) -> Iterable[Tuple[str, SubSnapState]]:
        if st.app_pc == "IDLE" and single_lock:
            yield (
                "Appender:Append(Seq=1) including notify",
                replace(st, app_pc="DONE", events=(1,), ch_seen=(1,) if st.sub_registered else ()),
            )
        elif st.app_pc == "IDLE":
            yield (
                "Appender:lock(mu)->commit(Seq=1)->unlock(mu)",
                SubSnapState("AFTER_MU", st.cons_pc, st.events + (1,), st.sub_registered, st.snap_seen, st.ch_seen),
            )
        elif st.app_pc == "AFTER_MU":
            ch_next = st.ch_seen + (1,) if st.sub_registered else st.ch_seen
            yield (
                f"Appender:notify(Seq=1,subRegistered={st.sub_registered})",
                SubSnapState("DONE", st.cons_pc, st.events, st.sub_registered, st.snap_seen, ch_next),
            )
        if st.cons_pc == "IDLE":
            yield (
                "Consumer:Subscribe(ch)",
                SubSnapState(st.app_pc, "SUBSCRIBED", st.events, True, st.snap_seen, st.ch_seen),
            )
        elif st.cons_pc == "SUBSCRIBED":
            # Snapshot() returns events with seq > 0
            snap = tuple(s for s in st.events if s > 0)
            yield (
                f"Consumer:Snapshot()->{list(snap)}",
                SubSnapState(st.app_pc, "DONE", st.events, st.sub_registered, snap, st.ch_seen),
            )

    def pred_e(st: SubSnapState) -> Optional[str]:
        if st.app_pc == "DONE" and st.cons_pc == "DONE":
            overlap = set(st.snap_seen) & set(st.ch_seen)
            if overlap:
                return (
                    f"Subscribe-then-Snapshot observed duplicate Seq {sorted(overlap)}: "
                    f"Snapshot()={list(st.snap_seen)}, ch={list(st.ch_seen)} (consumers must deduplicate by Seq)"
                )
        return None

    res_e = bfs_check(
        inv_id="GR52-I-04e",
        title="Subscribe-then-Snapshot can observe duplicate Seq across Append's two-lock gap (dedup required)",
        model="Concurrent Two-Lock stream.Log (Append vs Subscribe+Snapshot)",
        expect="COUNTEREXAMPLE",
        scope="1 Appender (Seq=1) + 1 Consumer doing Subscribe(ch) then Snapshot()",
        initial_states=[("Init(events=[0],next=1)", init_e)],
        step_fn=steps_e,
        predicate_fn=pred_e,
        max_states=max_states,
    )

    current_e = bfs_check(
        inv_id="I-04e",
        title="An append between Subscribe and Snapshot is observed twice",
        model="Single-lock stream.Log",
        expect="COUNTEREXAMPLE",
        scope=res_e.scope,
        initial_states=[("Init(events=[],next=1)", replace(init_e, events=()))],
        step_fn=lambda st: steps_e(st, single_lock=True),
        predicate_fn=pred_e,
        max_states=max_states,
    )

    # I-04f: Subscribe-then-Snapshot is NOT lossless under full channel + ring eviction
    @dataclass(frozen=True)
    class SubSnapLossState:
        ring_cap: int
        sub_cap: int
        events: Tuple[int, ...]
        evicted_seqs: Tuple[int, ...]
        evicted_before_snap: Tuple[int, ...]
        next_seq: int
        max_seq: int
        cons_pc: str  # "IDLE" | "SUBSCRIBED" | "DONE"
        snap_seen: Tuple[int, ...]
        ch_seen: Tuple[int, ...]
        drops: int
        appended_after_sub: Tuple[int, ...]

    init_f = SubSnapLossState(
        ring_cap=1,
        sub_cap=0,
        events=(),
        evicted_seqs=(),
        evicted_before_snap=(),
        next_seq=1,
        max_seq=2,
        cons_pc="IDLE",
        snap_seen=(),
        ch_seen=(),
        drops=0,
        appended_after_sub=(),
    )

    def steps_f(st: SubSnapLossState) -> Iterable[Tuple[str, SubSnapLossState]]:
        if st.cons_pc == "IDLE":
            yield (
                "Consumer:Subscribe(ch[cap=0])",
                SubSnapLossState(
                    st.ring_cap,
                    st.sub_cap,
                    st.events,
                    st.evicted_seqs,
                    st.evicted_before_snap,
                    st.next_seq,
                    st.max_seq,
                    "SUBSCRIBED",
                    st.snap_seen,
                    st.ch_seen,
                    st.drops,
                    st.appended_after_sub,
                ),
            )
        elif st.cons_pc == "SUBSCRIBED":
            snap = tuple(s for s in st.events if s > 0)
            yield (
                f"Consumer:Snapshot()->{list(snap)}",
                SubSnapLossState(
                    st.ring_cap,
                    st.sub_cap,
                    st.events,
                    st.evicted_seqs,
                    st.evicted_seqs,  # freeze events evicted strictly BEFORE Snapshot()
                    st.next_seq,
                    st.max_seq,
                    "DONE",
                    snap,
                    st.ch_seen,
                    st.drops,
                    st.appended_after_sub,
                ),
            )
        if st.next_seq <= st.max_seq:
            seq = st.next_seq
            combined = st.events + (seq,)
            evicted = st.evicted_seqs
            if len(combined) > st.ring_cap:
                cut = len(combined) - st.ring_cap
                evicted = evicted + combined[:cut]
                new_events = combined[cut:]
            else:
                new_events = combined
            ch_next = st.ch_seen
            drops_next = st.drops
            after_sub = st.appended_after_sub
            if st.cons_pc != "IDLE":
                after_sub = after_sub + (seq,)
                if len(ch_next) < st.sub_cap:
                    ch_next = ch_next + (seq,)
                else:
                    drops_next += 1
            yield (
                f"Appender:Append(Seq={seq})[ring={list(new_events)},evicted={list(evicted)},drops={drops_next}]",
                SubSnapLossState(
                    st.ring_cap,
                    st.sub_cap,
                    new_events,
                    evicted,
                    st.evicted_before_snap,
                    seq + 1,
                    st.max_seq,
                    st.cons_pc,
                    st.snap_seen,
                    ch_next,
                    drops_next,
                    after_sub,
                ),
            )

    def pred_f(st: SubSnapLossState) -> Optional[str]:
        # Witness an event appended after Subscribe that was BOTH dropped on full ch
        # AND evicted from the bounded ring strictly BEFORE Snapshot() ran.
        if st.cons_pc == "DONE":
            observed = set(st.snap_seen) | set(st.ch_seen)
            evicted_and_lost = [
                s for s in st.appended_after_sub if s in st.evicted_before_snap and s not in observed
            ]
            if evicted_and_lost:
                return (
                    f"Subscribe-then-Snapshot permanently lost Seq {evicted_and_lost}: "
                    f"dropped on full ch (drops={st.drops}) AND evicted from ring before Snapshot()={list(st.snap_seen)}"
                )
        return None

    res_f = bfs_check(
        inv_id="I-04f",
        title="Subscribe-then-Snapshot is NOT lossless when subscriber channel is full and ring evicts before Snapshot",
        model="Concurrent stream.Log (Bounded Ring + Bounded Subscriber Channel)",
        expect="COUNTEREXAMPLE",
        scope="ring_cap=1, sub_cap=0, Seq in {1,2}, Subscribe before Appends then Snapshot",
        initial_states=[("Init(ringCap=1,subCap=0,next=1)", init_f)],
        step_fn=steps_f,
        predicate_fn=pred_f,
        max_states=max_states,
    )

    return res_a, res_b, res_c, res_d, current_d, res_e, current_e, res_f


@dataclass(frozen=True)
class SingleLockState:
    # One fixed registration, no channel reader. Ring eviction is orthogonal
    # to notification order and checked separately in I-01 and I-04f.
    capacity: int
    pending: Tuple[str, ...] = ("T1", "T2")
    owner: Optional[str] = None
    appended: int = 0
    delivered: Tuple[int, ...] = ()
    drops: int = 0
    observed: Optional[Tuple[int, int, int]] = None


def single_lock_steps(st: SingleLockState) -> Iterable[Tuple[str, SingleLockState]]:
    if st.owner is None:
        for writer in st.pending:
            pending = tuple(w for w in st.pending if w != writer)
            yield f"{writer}:lock(mu)", replace(st, pending=pending, owner=writer)
        if st.observed is None:
            obs = (st.appended, st.drops, len(st.delivered))
            yield f"Stats{obs}", replace(st, observed=obs)
    elif st.appended == len(st.delivered) + st.drops:
        # Keep the intermediate state explicit. No other writer or Stats
        # can proceed while notifyLocked is still pending.
        seq = st.appended + 1
        yield f"{st.owner}:commit({seq})", replace(st, appended=seq)
    elif len(st.delivered) < st.capacity:
        yield f"{st.owner}:send+unlock", replace(
            st, delivered=st.delivered + (st.appended,), owner=None
        )
    else:
        yield f"{st.owner}:drop+unlock", replace(st, drops=st.drops + 1, owner=None)


def check_i04_single_lock(max_states: int) -> Tuple[CheckResult, ...]:
    def order(st: SingleLockState) -> Optional[str]:
        if st.delivered != tuple(range(1, len(st.delivered) + 1)):
            return f"out-of-order delivery {st.delivered}"
        return None

    def observation(st: SingleLockState) -> Optional[str]:
        if st.observed is not None:
            appended, dropped, delivered = st.observed
            if delivered + dropped != appended:
                return f"inconsistent Stats observation {st.observed}"
        return None

    def progress(st: SingleLockState) -> Optional[str]:
        if st.owner is not None or st.pending:
            if not any(single_lock_steps(st)):
                return f"deadlock {st}"
        elif st.appended != 2 or len(st.delivered) != min(2, st.capacity) or (
            len(st.delivered) + st.drops != st.appended
        ):
            return f"quiescent accounting failure {st}"
        return None

    return tuple(
        bfs_check(
            inv_id=inv_id,
            title=title,
            model="Single-lock stream.Log",
            expect="HOLD",
            scope="2 writers, 1 Stats, one fixed open channel (cap 0/1/2), no reader, terminating non-reentrant Redact",
            initial_states=[(f"Init(subCap={cap})", SingleLockState(cap)) for cap in (0, 1, 2)],
            step_fn=single_lock_steps,
            predicate_fn=predicate,
            max_states=max_states,
        )
        for inv_id, title, predicate in (
            ("I-04a", "Sequence-ordered live delivery", order),
            ("I-04b", "Stats includes all delivery attempts through its observed prefix", observation),
            ("I-04c", "Progress and quiescent conservation", progress),
        )
    )


# ============================================================================
# Model C: Sequential internal/protocolrun Plan & Runner State Machine
# Mirrors plan.go:208-315, run.go:107-368
# ============================================================================

@dataclass(frozen=True)
class PlanStepSpec:
    action: str  # "connect" | "send" | "await" | "close"
    from_start: bool = False
    keep_unmatched: bool = False
    max_messages: int = 3
    match_tag: str = ""  # message tag to match


@dataclass(frozen=True)
class InboxMsg:
    seq: int
    tag: str
    size: int


@dataclass(frozen=True)
class StepOutcome:
    index: int
    action: str
    state: str  # "passed" | "failed"
    cursor_before: int
    cursor_after: int
    skipped_retained_flags: Tuple[bool, ...]


@dataclass(frozen=True)
class PlanRunResult:
    state: str  # "passed" | "failed" | "canceled" | "timed_out"
    failed_step: int
    steps: Tuple[StepOutcome, ...]
    buf_len: int
    buf_bytes: int
    pulled: int
    cursor: int
    received_count: int
    bytes_received: int
    close_calls: Tuple[Tuple[int, str], ...]
    close_code: int
    close_reason: str
    error: str
    max_retain: int
    max_received_bytes: int
    max_message_bytes: int


def validate_plan_actions(actions: Tuple[str, ...], version: int = 1, fields_valid: bool = True) -> bool:
    """Mirrors Plan.Validate() version + action transition rules (plan.go:208-315)."""
    if version not in (0, 1):
        return False
    if not fields_valid:
        return False
    if len(actions) == 0 or len(actions) > 128:
        return False
    seen_connect = False
    closed = False
    for act in actions:
        if act == "connect":
            if seen_connect or closed:
                return False
            seen_connect = True
        elif act in ("send", "await"):
            if not seen_connect or closed:
                return False
        elif act == "close":
            if not seen_connect or closed:
                return False
            closed = True
        else:
            return False
    return seen_connect


def run_protocol_plan(
    steps: Tuple[PlanStepSpec, ...],
    inbox: Tuple[InboxMsg, ...],
    *,
    max_retain: int = 4,
    max_received_bytes: int = 100,
    max_message_bytes: int = 100,
    connect_err: bool = False,
    explicit_close_err: bool = False,
    auto_close_err: bool = False,
    late_ctx_err: str = "",  # "" | "canceled" | "deadline"
) -> PlanRunResult:
    """Exact deterministic translation of protocolrun.Run (internal/protocolrun/run.go:107-368)."""
    res_state = "passed"
    res_error = ""
    failed_step = -1
    res_close_code = 0
    res_close_reason = ""
    res_received_count = 0
    res_bytes_received = 0

    buf: List[InboxMsg] = []
    pulled = 0
    cursor = 0
    total_bytes = 0
    inbox_pos = 0
    close_calls: List[Tuple[int, str]] = []
    tr_close_code = 0
    tr_close_reason = ""

    def tr_close(code: int, reason: str, fail: bool) -> bool:
        nonlocal tr_close_code, tr_close_reason
        close_calls.append((code, reason))
        tr_close_code = code
        tr_close_reason = reason
        return not fail

    out_steps: List[StepOutcome] = []
    closed = False

    for i, step in enumerate(steps):
        sr_state = "passed"
        sr_error = ""
        cursor_before = cursor
        skipped_ret: List[bool] = []

        if step.action == "connect":
            if connect_err:
                sr_state = "failed"
                sr_error = "connect failed"
        elif step.action == "send":
            pass
        elif step.action == "await":
            start = 0 if step.from_start else cursor
            scan_cur = start
            scanned = 0
            skipped_cnt = 0
            while True:
                if scan_cur >= pulled:
                    if inbox_pos >= len(inbox):
                        # awaitTimeout (run.go:310-326)
                        skipped_ret = [step.keep_unmatched] * skipped_cnt
                        if (not step.keep_unmatched) and scan_cur > cursor:
                            cursor = scan_cur
                        sr_state = "failed"
                        sr_error = f"await timeout after examining {skipped_cnt} message(s)"
                        break
                    msg = inbox[inbox_pos]
                    inbox_pos += 1
                    # receive() (run.go:350-368)
                    if msg.size > max_message_bytes:
                        sr_state = "failed"
                        sr_error = f"received message exceeds {max_message_bytes} bytes"
                        break
                    total_bytes += msg.size
                    res_received_count += 1
                    res_bytes_received += msg.size
                    if total_bytes > max_received_bytes:
                        sr_state = "failed"
                        sr_error = f"total received bytes exceed {max_received_bytes}"
                        break
                    if len(buf) >= max_retain:
                        sr_state = "failed"
                        sr_error = f"retained message bound of {max_retain} reached; the plan did not consume messages"
                        break
                    buf.append(msg)
                    pulled += 1

                msg = buf[scan_cur]
                scan_cur += 1
                scanned += 1
                if msg.tag == step.match_tag:
                    if scan_cur > cursor:
                        cursor = scan_cur
                    skipped_ret = [False] * skipped_cnt
                    break
                skipped_cnt += 1
                if scanned >= step.max_messages:
                    # BUG at run.go:299: unguarded `r.cursor = cursor`!
                    cursor = scan_cur
                    skipped_ret = [False] * skipped_cnt
                    sr_state = "failed"
                    sr_error = f"examined {scanned} messages without a match (maxMessages)"
                    break
        elif step.action == "close":
            closed = True
            ok = tr_close(1000, "done", explicit_close_err)
            res_close_code = 1000
            res_close_reason = "done"
            if not ok:
                sr_state = "failed"
                sr_error = "close failed"

        out_steps.append(
            StepOutcome(
                index=i,
                action=step.action,
                state=sr_state,
                cursor_before=cursor_before,
                cursor_after=cursor,
                skipped_retained_flags=tuple(skipped_ret),
            )
        )
        if sr_state != "passed":
            failed_step = i
            res_state = "failed"
            res_error = sr_error
            break

    # Post-loop finalization (run.go:167-191)
    if res_state == "failed":
        tr_close(1011, "plan failed", False)
        if tr_close_code != 0:
            res_close_code, res_close_reason = tr_close_code, tr_close_reason
    elif not closed:
        if not tr_close(1000, "plan complete", auto_close_err):
            res_error = "automatic close failed"
            res_state = "failed"
        else:
            res_close_code, res_close_reason = 1000, "plan complete"

    if late_ctx_err == "deadline":
        res_state = "timed_out"
        if res_error == "":
            res_error = "total plan deadline exceeded"
    elif late_ctx_err == "canceled":
        res_state = "canceled"
        if res_error == "":
            res_error = "plan canceled"

    return PlanRunResult(
        state=res_state,
        failed_step=failed_step,
        steps=tuple(out_steps),
        buf_len=len(buf),
        buf_bytes=sum(m.size for m in buf),
        pulled=pulled,
        cursor=cursor,
        received_count=res_received_count,
        bytes_received=res_bytes_received,
        close_calls=tuple(close_calls),
        close_code=res_close_code,
        close_reason=res_close_reason,
        error=res_error,
        max_retain=max_retain,
        max_received_bytes=max_received_bytes,
        max_message_bytes=max_message_bytes,
    )


def check_i07_plan_grammar_and_prefix(max_states: int) -> CheckResult:
    """Checks exact regular language of Plan.Validate() (Version in {0,1}, valid per-step fields)
    and fail-fast step prefix of len>=1 in Run() (non-nil plan & non-nil Transport; nil tr yields len==0)."""
    alphabet = ("connect", "send", "await", "close", "unknown")

    def matches_grammar(actions: Tuple[str, ...]) -> bool:
        if len(actions) == 0 or actions[0] != "connect":
            return False
        end = len(actions)
        if actions[-1] == "close":
            end -= 1
        return all(a in ("send", "await") for a in actions[1:end])

    def steps(actions: Tuple[str, ...]) -> Iterable[Tuple[str, Tuple[str, ...]]]:
        if len(actions) >= 4:
            return
        for a in alphabet:
            yield (f"append({a})", actions + (a,))

    def pred(actions: Tuple[str, ...]) -> Optional[str]:
        if len(actions) == 0:
            return None
        # Check version gating: version 2 must always be rejected (plan.go:212-217)
        if validate_plan_actions(actions, version=2, fields_valid=True):
            return f"Validate accepted unsupported version=2 for {actions}"
        # Check invalid-field gating: invalid per-step fields must always be rejected
        if validate_plan_actions(actions, version=1, fields_valid=False):
            return f"Validate accepted invalid fields for {actions}"
        valid0 = validate_plan_actions(actions, version=0, fields_valid=True)
        valid1 = validate_plan_actions(actions, version=1, fields_valid=True)
        gram = matches_grammar(actions)
        if valid0 != gram or valid1 != gram:
            return f"Validate({actions})=(v0:{valid0},v1:{valid1}) != grammar={gram}"
        if valid1:
            # Verify Run() with non-nil plan & non-nil transport produces a valid fail-fast prefix of len >= 1
            plan_steps = tuple(
                PlanStepSpec(action=a, match_tag="ok", max_messages=1) for a in actions
            )
            for inbox in ((), (InboxMsg(1, "ok", 1), InboxMsg(2, "ok", 1))):
                res = run_protocol_plan(plan_steps, inbox)
                if not (1 <= len(res.steps) <= len(plan_steps)):
                    return f"Run steps len {len(res.steps)} out of [1,{len(plan_steps)}]"
                for k, sr in enumerate(res.steps):
                    if sr.index != k or sr.action != plan_steps[k].action:
                        return f"step {k} index/action mismatch"
                    if k < len(res.steps) - 1 and sr.state != "passed":
                        return f"non-final step {k} was not passed"
                if res.steps[-1].state != "passed":
                    if res.failed_step != len(res.steps) - 1:
                        return f"FailedStep={res.failed_step} != last={len(res.steps)-1}"
                else:
                    if len(res.steps) != len(plan_steps) or res.failed_step != -1:
                        return "all-passed prefix did not run full plan or set FailedStep"
        return None

    return bfs_check(
        inv_id="I-07",
        title="protocolrun Plan.Validate() (Version in {0,1}, valid fields) == Connect.(Send|Await)*.Close? and Run() (non-nil plan & tr) runs fail-fast prefix len>=1",
        model="Sequential protocolrun Plan + Run",
        expect="HOLD",
        scope="all action sequences over {connect,send,await,close,unknown} len 1..4, Version in {0,1,2}, valid/invalid fields, non-nil plan & Transport",
        initial_states=[("Init(steps=[])", ())],
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i08_cursor_current_monotonicity(max_states: int) -> CheckResult:
    """Checks buffer bounds and cursor monotonicity for all CursorCurrent-only plans."""
    step_choices = (
        PlanStepSpec("await", from_start=False, keep_unmatched=False, max_messages=1, match_tag="A"),
        PlanStepSpec("await", from_start=False, keep_unmatched=True, max_messages=1, match_tag="A"),
        PlanStepSpec("await", from_start=False, keep_unmatched=False, max_messages=2, match_tag="B"),
        PlanStepSpec("await", from_start=False, keep_unmatched=True, max_messages=2, match_tag="B"),
        PlanStepSpec("send"),
    )
    inboxes = (
        (),
        (InboxMsg(1, "A", 1),),
        (InboxMsg(1, "B", 1),),
        (InboxMsg(1, "A", 1), InboxMsg(2, "B", 1)),
        (InboxMsg(1, "B", 1), InboxMsg(2, "A", 1)),
        (InboxMsg(1, "X", 1), InboxMsg(2, "Y", 1), InboxMsg(3, "B", 1)),
    )

    init: Tuple[PlanStepSpec, ...] = (PlanStepSpec("connect"),)

    def steps(plan: Tuple[PlanStepSpec, ...]) -> Iterable[Tuple[str, Tuple[PlanStepSpec, ...]]]:
        if len(plan) >= 4:
            return
        for sc in step_choices:
            label = (
                f"add(await,keep={sc.keep_unmatched},max={sc.max_messages},match={sc.match_tag})"
                if sc.action == "await"
                else "add(send)"
            )
            yield (label, plan + (sc,))

    def pred(plan: Tuple[PlanStepSpec, ...]) -> Optional[str]:
        for inbox in inboxes:
            res = run_protocol_plan(plan, inbox, max_retain=3)
            if res.buf_len != res.pulled or res.buf_len > res.max_retain:
                return f"buffer invariant broken: buf_len={res.buf_len}, pulled={res.pulled}, max={res.max_retain}"
            if not (0 <= res.cursor <= res.pulled):
                return f"cursor out of range: cursor={res.cursor}, pulled={res.pulled}"
            for sr in res.steps:
                if sr.cursor_after < sr.cursor_before:
                    return f"cursor moved backwards: step {sr.index} {sr.cursor_before}->{sr.cursor_after}"
                if sr.action == "await" and sr.state == "failed" and "timeout" in res.error:
                    spec = plan[sr.index]
                    if spec.keep_unmatched and sr.cursor_after != sr.cursor_before:
                        return f"keepUnmatched timeout moved cursor: {sr.cursor_before}->{sr.cursor_after}"
                    if any(flag != spec.keep_unmatched for flag in sr.skipped_retained_flags):
                        return "SkippedFact.Retained mismatch on timeout"
        return None

    return bfs_check(
        inv_id="I-08",
        title="protocolrun CursorCurrent-only plans maintain 0 <= cursor <= pulled == len(buf) <= maxRetain and monotonic cursor",
        model="Sequential protocolrun Run (CursorCurrent)",
        expect="HOLD",
        scope="plans of length 1..4 (connect + send/await[Current]), 6 synthetic inboxes (0..3 msgs), maxRetain=3",
        initial_states=[("Init([connect])", init)],
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i09_cursor_start_regression(max_states: int) -> CheckResult:
    """Discovers CursorStart + maxMessages moving r.cursor backwards (run.go:299)."""
    step_choices = (
        PlanStepSpec("await", from_start=False, max_messages=2, match_tag="target"),
        PlanStepSpec("await", from_start=True, max_messages=1, match_tag="never"),
        PlanStepSpec("await", from_start=True, max_messages=2, match_tag="target"),
    )
    inbox = (InboxMsg(1, "noise", 1), InboxMsg(2, "target", 1))
    init: Tuple[PlanStepSpec, ...] = (PlanStepSpec("connect"),)

    def steps(plan: Tuple[PlanStepSpec, ...]) -> Iterable[Tuple[str, Tuple[PlanStepSpec, ...]]]:
        if len(plan) >= 4:
            return
        for sc in step_choices:
            mode = "start" if sc.from_start else "current"
            yield (f"add(await,{mode},max={sc.max_messages},match={sc.match_tag})", plan + (sc,))

    def pred(plan: Tuple[PlanStepSpec, ...]) -> Optional[str]:
        res = run_protocol_plan(plan, inbox, max_retain=4)
        for sr in res.steps:
            if sr.cursor_after < sr.cursor_before:
                return (
                    f"step {sr.index} moved r.cursor backwards: CursorBefore={sr.cursor_before} -> "
                    f"CursorAfter={sr.cursor_after} (error={res.error!r})"
                )
        return None

    return bfs_check(
        inv_id="I-09",
        title="protocolrun CursorStart await hitting maxMessages moves r.cursor backwards (run.go:299)",
        model="Sequential protocolrun Run (CursorStart + CursorCurrent)",
        expect="COUNTEREXAMPLE",
        scope="plans length 1..4 over CursorCurrent/CursorStart awaits, inbox=[noise, target]",
        initial_states=[("Init([connect],inbox=[noise,target])", init)],
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i10_receive_accounting_and_retain_cap(max_states: int) -> CheckResult:
    """Discovers receive() incrementing ReceivedCount/BytesReceived before MaxRetainMessages/MaxReceivedBytes check."""
    @dataclass(frozen=True)
    class RecvCase:
        max_retain: int
        max_recv_bytes: int
        inbox: Tuple[InboxMsg, ...]
        awaits: int

    inits = [
        ("Init(maxRetain=1,maxRecvBytes=10,inbox=[])", RecvCase(1, 10, (), 0)),
        ("Init(maxRetain=4,maxRecvBytes=2,inbox=[])", RecvCase(4, 2, (), 0)),
    ]

    def steps(rc: RecvCase) -> Iterable[Tuple[str, RecvCase]]:
        if len(rc.inbox) < 3:
            seq = len(rc.inbox) + 1
            for sz in (1, 2):
                yield (
                    f"inbox+=msg(seq={seq},size={sz}B)",
                    RecvCase(rc.max_retain, rc.max_recv_bytes, rc.inbox + (InboxMsg(seq, "ok", sz),), rc.awaits),
                )
        if rc.awaits < 3:
            yield (
                f"plan+=await(match=ok) [#{rc.awaits+1}]",
                RecvCase(rc.max_retain, rc.max_recv_bytes, rc.inbox, rc.awaits + 1),
            )

    def pred(rc: RecvCase) -> Optional[str]:
        plan = (PlanStepSpec("connect"),) + tuple(
            PlanStepSpec("await", from_start=False, max_messages=3, match_tag="ok")
            for _ in range(rc.awaits)
        )
        res = run_protocol_plan(
            plan,
            rc.inbox,
            max_retain=rc.max_retain,
            max_received_bytes=rc.max_recv_bytes,
            max_message_bytes=10,
        )
        if res.received_count != res.buf_len:
            return (
                f"ReceivedCount={res.received_count} != len(r.buf)={res.buf_len} "
                f"(BytesReceived={res.bytes_received}, buf_bytes={res.buf_bytes}, "
                f"maxRetain={rc.max_retain}, maxRecvBytes={rc.max_recv_bytes}, error={res.error!r})"
            )
        if res.bytes_received > rc.max_recv_bytes:
            return f"BytesReceived={res.bytes_received} exceeded MaxReceivedBytes={rc.max_recv_bytes}"
        return None

    return bfs_check(
        inv_id="I-10",
        title="protocolrun receive() increments ReceivedCount/BytesReceived before rejecting on MaxRetainMessages/MaxReceivedBytes",
        model="Sequential protocolrun Run + receive()",
        expect="COUNTEREXAMPLE",
        scope="maxRetain in {1,4}, maxRecvBytes in {2,10}, 0..3 messages (1B/2B), 0..3 sequential awaits",
        initial_states=inits,
        step_fn=steps,
        predicate_fn=pred,
        max_states=max_states,
    )


def check_i11_terminal_state_and_close_invariants(max_states: int) -> Tuple[CheckResult, CheckResult, CheckResult]:
    @dataclass(frozen=True)
    class TermCase:
        has_explicit_close: bool
        explicit_close_err: bool
        auto_close_err: bool
        late_ctx_err: str

    def all_cases_steps(tc: Optional[TermCase]) -> Iterable[Tuple[str, TermCase]]:
        if tc is not None:
            return
        for hc in (False, True):
            for ece in (False, True):
                if not hc and ece:
                    continue
                for ace in (False, True):
                    if hc and ace:
                        continue
                    for lce in ("", "canceled", "deadline"):
                        c = TermCase(hc, ece, ace, lce)
                        yield (
                            f"Run(explicitClose={hc},explicitErr={ece},autoErr={ace},lateCtx={lce or 'none'})",
                            c,
                        )

    def eval_case(tc: TermCase) -> PlanRunResult:
        plan = (PlanStepSpec("connect"), PlanStepSpec("close")) if tc.has_explicit_close else (PlanStepSpec("connect"),)
        return run_protocol_plan(
            plan,
            (),
            explicit_close_err=tc.explicit_close_err,
            auto_close_err=tc.auto_close_err,
            late_ctx_err=tc.late_ctx_err,
        )

    def pred_a(tc: Optional[TermCase]) -> Optional[str]:
        if tc is None or tc.explicit_close_err or tc.auto_close_err:
            return None
        res = eval_case(tc)
        if all(s.state == "passed" for s in res.steps) and res.state != "passed":
            return (
                f"all {len(res.steps)} step(s) passed and close succeeded, yet late ctx overwrote "
                f"res.State={res.state!r} with FailedStep={res.failed_step}, error={res.error!r}"
            )
        return None

    def pred_b(tc: Optional[TermCase]) -> Optional[str]:
        if tc is None or tc.late_ctx_err != "":
            return None
        res = eval_case(tc)
        if res.state == "failed" and res.failed_step < 0:
            return (
                f"res.State='failed' with FailedStep={res.failed_step} while all {len(res.steps)} step(s) "
                f"passed (error={res.error!r})"
            )
        return None

    def pred_c(tc: Optional[TermCase]) -> Optional[str]:
        if tc is None or tc.late_ctx_err != "":
            return None
        res = eval_case(tc)
        if len(res.close_calls) > 1:
            return (
                f"tr.Close called {len(res.close_calls)} times: {res.close_calls}; "
                f"final res.CloseCode={res.close_code} (overwrote explicit close code 1000)"
            )
        return None

    res_a = bfs_check(
        inv_id="I-11a",
        title="protocolrun Run() overwrites StatePassed with StateCanceled/StateTimedOut on late runCtx expiry",
        model="Sequential protocolrun Run finalization",
        expect="COUNTEREXAMPLE",
        scope="connect[+close], lateCtx in {none, canceled, deadline} (run.go:180-190)",
        initial_states=[("Init", None)],
        step_fn=all_cases_steps,
        predicate_fn=pred_a,
        max_states=max_states,
    )
    res_b = bfs_check(
        inv_id="I-11b",
        title="protocolrun Run() auto-close failure produces StateFailed with FailedStep=-1 and all steps StatePassed",
        model="Sequential protocolrun Run finalization",
        expect="COUNTEREXAMPLE",
        scope="connect without explicit close, auto_close_err=True (run.go:172-176)",
        initial_states=[("Init", None)],
        step_fn=all_cases_steps,
        predicate_fn=pred_b,
        max_states=max_states,
    )
    res_c = bfs_check(
        inv_id="I-11c",
        title="protocolrun Run() explicit Close failure triggers second Close(1011) via abort() and overwrites CloseCode",
        model="Sequential protocolrun Run finalization",
        expect="COUNTEREXAMPLE",
        scope="connect+close with explicit_close_err=True (run.go:149-151,167-171)",
        initial_states=[("Init", None)],
        step_fn=all_cases_steps,
        predicate_fn=pred_c,
        max_states=max_states,
    )
    return res_a, res_b, res_c


# ============================================================================
# Model D: Concurrent WebSocketTransport Frame Queue (websocket_transport.go:63-81, 138-193)
# ============================================================================

@dataclass(frozen=True)
class WSTransportState:
    q_cap: int
    frames: Tuple[int, ...]  # frame IDs queued
    next_fid: int
    overflow: str
    done_closed: bool
    received: Tuple[int, ...]
    timeout_after_overflow: bool
    max_frames: int


def ws_transport_steps(st: WSTransportState) -> Iterable[Tuple[str, WSTransportState]]:
    # Producer: inbound frame while connection is open (websocket_transport.go:66-81)
    if not st.done_closed and st.next_fid <= st.max_frames:
        fid = st.next_fid
        if len(st.frames) < st.q_cap:
            yield (
                f"ReadPump:FrameHandler(f{fid})->enqueued",
                WSTransportState(
                    st.q_cap,
                    st.frames + (fid,),
                    fid + 1,
                    st.overflow,
                    st.done_closed,
                    st.received,
                    st.timeout_after_overflow,
                    st.max_frames,
                ),
            )
        else:
            ov = st.overflow or "websocket frame queue overflowed"
            yield (
                f"ReadPump:FrameHandler(f{fid})->FULL(setOverflow,drop f{fid})",
                WSTransportState(
                    st.q_cap,
                    st.frames,
                    fid + 1,
                    ov,
                    st.done_closed,
                    st.received,
                    st.timeout_after_overflow,
                    st.max_frames,
                ),
            )
    # Consumer: Receive(ctx) — websocket_transport.go:149-162
    if len(st.frames) > 0:
        msg = st.frames[0]
        yield (
            f"Runner:Receive()->(f{msg},nil)",
            WSTransportState(
                st.q_cap,
                st.frames[1:],
                st.next_fid,
                st.overflow,
                st.done_closed,
                st.received + (msg,),
                st.timeout_after_overflow,
                st.max_frames,
            ),
        )
    elif not st.done_closed and not st.timeout_after_overflow:
        # Connection still open and frames empty: Receive blocks until ctx.Done()
        # and NEVER inspects t.overflowMessage() (only closedError() checks it!).
        yield (
            "Runner:Receive()->ctx.Done(DeadlineExceeded)",
            WSTransportState(
                st.q_cap,
                st.frames,
                st.next_fid,
                st.overflow,
                st.done_closed,
                st.received,
                st.overflow != "",
                st.max_frames,
            ),
        )
    # Connection close event
    if not st.done_closed:
        yield (
            "Transport:close(done)",
            WSTransportState(
                st.q_cap,
                st.frames,
                st.next_fid,
                st.overflow,
                True,
                st.received,
                st.timeout_after_overflow,
                st.max_frames,
            ),
        )


def check_i12_ws_transport_silent_overflow(max_states: int) -> Tuple[CheckResult, CheckResult]:
    """Mirrors WebSocketTransport FrameHandler + Receive (websocket_transport.go:63-81,138-193).
    Scaled queue cap=1 (production defaultFrameQueue=64 has identical semantics at 65 frames)."""
    init = WSTransportState(
        q_cap=1,
        frames=(),
        next_fid=1,
        overflow="",
        done_closed=False,
        received=(),
        timeout_after_overflow=False,
        max_frames=3,
    )

    def pred_a(st: WSTransportState) -> Optional[str]:
        if st.timeout_after_overflow:
            return (
                f"overflow ({st.overflow!r}) was silently masked as context.DeadlineExceeded "
                f"by a subsequent Receive() because done stayed open; received={list(st.received)}"
            )
        return None

    def pred_b(st: WSTransportState) -> Optional[str]:
        for i in range(len(st.received) - 1):
            if st.received[i + 1] != st.received[i] + 1:
                return (
                    f"silent frame gap delivered to Runner: received={list(st.received)} "
                    f"after drop ({st.overflow!r})"
                )
        return None

    res_a = bfs_check(
        inv_id="I-12a",
        title="WebSocketTransport masks prior frame queue overflow as DeadlineExceeded while connection stays open",
        model="Concurrent WebSocketTransport FrameHandler + Receive",
        expect="COUNTEREXAMPLE",
        scope="scaled q_cap=1 (prod defaultFrameQueue=64), up to 3 frames, concurrent Receive/ctx.Done/done",
        initial_states=[("Init(q_cap=1,done=open)", init)],
        step_fn=ws_transport_steps,
        predicate_fn=pred_a,
        max_states=max_states,
    )
    res_b = bfs_check(
        inv_id="I-12b",
        title="WebSocketTransport delivers post-overflow frame with silent gap while connection stays open",
        model="Concurrent WebSocketTransport FrameHandler + Receive",
        expect="COUNTEREXAMPLE",
        scope="scaled q_cap=1 (prod defaultFrameQueue=64), up to 3 frames, concurrent Receive/done",
        initial_states=[("Init(q_cap=1,done=open)", init)],
        step_fn=ws_transport_steps,
        predicate_fn=pred_b,
        max_states=max_states,
    )
    return res_a, res_b


def run_all(max_states: int) -> List[CheckResult]:
    results: List[CheckResult] = []
    results.append(check_i01_retention_and_conservation(max_states))
    results.append(check_i02_sequence_contiguity_and_counters(max_states))
    results.append(check_i02_uint64_wrap_boundary(max_states))
    results.append(check_i03_first_append_cursor_zero(max_states))
    results.append(check_i03_one_based(max_states))
    results.extend(check_i04_single_lock(max_states))
    results.extend(check_i04_history_and_frame_delivery(max_states))
    results.extend(check_i05_truncation_and_redaction(max_states))
    results.append(check_i06_subscribe_stop_idempotency(max_states, historical=True))
    results.append(check_i06_subscribe_stop_idempotency(max_states))
    results.append(check_i07_plan_grammar_and_prefix(max_states))
    results.append(check_i08_cursor_current_monotonicity(max_states))
    results.append(check_i09_cursor_start_regression(max_states))
    results.append(check_i10_receive_accounting_and_retain_cap(max_states))
    results.extend(check_i11_terminal_state_and_close_invariants(max_states))
    results.extend(check_i12_ws_transport_silent_overflow(max_states))
    return results


def main(argv: Sequence[str]) -> int:
    parser = argparse.ArgumentParser(
        description="Bounded model checker for GoRequest stream.Log and protocolrun invariants (GR52-I)."
    )
    parser.add_argument(
        "--max-states",
        type=int,
        default=50000,
        help="Strict per-check explored state budget (default: 50000).",
    )
    parser.add_argument(
        "--json",
        action="store_true",
        help="Emit machine-readable JSON summary.",
    )
    args = parser.parse_args(argv)
    if args.max_states <= 0:
        print("error: --max-states must be positive", file=sys.stderr)
        return 2

    results = run_all(args.max_states)
    all_matched = all(r.matched_expectation for r in results)

    if args.json:
        payload = {
            "max_states": args.max_states,
            "all_matched_expectation": all_matched,
            "checks": [
                {
                    "id": r.inv_id,
                    "title": r.title,
                    "model": r.model,
                    "expect": r.expect,
                    "matched_expectation": r.matched_expectation,
                    "scope": r.scope,
                    "states_explored": r.states_explored,
                    "transitions_explored": r.transitions_explored,
                    "truncated_by_limit": r.truncated_by_limit,
                    "counterexample": list(r.counterexample) if r.counterexample is not None else None,
                    "violation_detail": r.violation_detail,
                }
                for r in results
            ],
        }
        print(json.dumps(payload, indent=2))
        return 0 if all_matched else 1

    print(f"GR52-I Bounded Invariant Model Checker (max_states={args.max_states} per check)")
    print("=" * 88)
    for r in results:
        status = "OK" if r.matched_expectation else "MISMATCH"
        outcome = "HOLD (0 counterexamples)" if r.counterexample is None else f"COUNTEREXAMPLE (len={len(r.counterexample)-1})"
        trunc = " [STATE_LIMIT_HIT]" if r.truncated_by_limit else ""
        print(f"[{status}] {r.inv_id}: {r.title}")
        print(f"  model:       {r.model}")
        print(f"  expect:      {r.expect} | observed: {outcome}{trunc}")
        print(f"  scope:       {r.scope}")
        print(f"  explored:    states={r.states_explored}, transitions={r.transitions_explored} (limit={r.state_limit})")
        if r.counterexample is not None:
            print(f"  shortest_ce: {' -> '.join(r.counterexample)}")
            print(f"  detail:      {r.violation_detail}")
        print("-" * 88)

    hold_ok = sum(1 for r in results if r.expect == "HOLD" and r.matched_expectation)
    hold_tot = sum(1 for r in results if r.expect == "HOLD")
    ce_ok = sum(1 for r in results if r.expect == "COUNTEREXAMPLE" and r.matched_expectation)
    ce_tot = sum(1 for r in results if r.expect == "COUNTEREXAMPLE")
    total_states = sum(r.states_explored for r in results)
    total_trans = sum(r.transitions_explored for r in results)
    print(
        f"SUMMARY: {len(results)} checks | HOLD matched {hold_ok}/{hold_tot} | "
        f"COUNTEREXAMPLE matched {ce_ok}/{ce_tot} | "
        f"total states={total_states}, total transitions={total_trans}"
    )
    if not all_matched:
        print("RESULT: FAIL (one or more declared claims did not match expectation)", file=sys.stderr)
        return 1
    print("RESULT: PASS (all declared HOLD and COUNTEREXAMPLE claims matched within finite bounds)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
