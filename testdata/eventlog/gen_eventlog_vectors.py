# Erzeugt testdata/eventlog/merge.json (gemeinsame Vektoren fuer iOS EventLogVectorTests und
# Android EventLogVectorsTest). Aufruf: python3 -I testdata/eventlog/gen_eventlog_vectors.py [Ausgabe]
# (ohne Argument: merge.json neben diesem Skript). Die Erwartungen sind von Hand geschrieben (nach dem
# Verhalten von iOS), nicht aus Code erzeugt; die JSON-Datei ist aus diesem Skript reproduzierbar.
#
# WICHTIG: Vektoren duerfen nur Zeichen bis Unicode 11 enthalten. Auf Android-Geraeten mit minSdk 29
# gilt die ICU-Version des Geraets (Android 10 = Unicode 11); spaeter vergebene Zeichen gelten dort als
# "nicht vergeben" und wuerden von `clean` entfernt, auf iOS und in der JDK-17-Pruefung (Unicode 13) nicht.
#
# Format (Zeiten: Sekunden seit Epoch, auch mit Nachkommastellen):
#   case: name, now, before, histories, after, saves, optional: after_all (entries(nil)),
#         after_other (entries des zweiten Clusters), stored (Stand der Ablage nach dem Lauf)
#   history: events, recording_since, covered_since, truncated_before, optional: now (setzt die Uhr vor
#         dem Zusammenfuehren), cluster (Standard: erster Cluster)
#   entry: optional cluster (Standard: erster Cluster)
#   Farben im Event: green|yellow|red; "grey" und "unspecified" = unbekannt (from => verworfen, to => grau).
import json, sys
N = 1_800_000_000
CL = "00000000-0000-0000-0000-00000000000a"
CL2 = "00000000-0000-0000-0000-00000000000b"
DAY = 86400
def ev(id, t, frm, to, nodes=None, crash=None, stuck=None, pc=None, ps=None, node_event=None):
    e = {"id": id, "time": t}
    if node_event is not None:
        e["node_event"] = node_event
        return e
    e["from"] = frm; e["to"] = to
    e["not_ready_nodes"] = nodes or []
    e["crashing_pods"] = [{"namespace": a, "name": b, "restarts": r} for a, b, r in (crash or [])]
    e["stuck_pods"] = [{"namespace": a, "name": b, "reason": r} for a, b, r in (stuck or [])]
    e["pods_crashing"] = len(crash or []) if pc is None else pc
    e["pods_stuck"] = len(stuck or []) if ps is None else ps
    return e
def ne(id, t, kind, name, reason=""):
    return ev(id, t, None, None, node_event={"kind": kind, "name": name, "reason": reason})
def en(id, t, kind, frm=None, to=None, reasons=None, merged_at=None, cluster=None):
    e = {"id": id, "time": t, "kind": kind, "from": frm, "to": to, "reasons": reasons or [], "merged_at": merged_at}
    if cluster is not None:
        e["cluster"] = cluster
    return e
def hist(events, rs=None, cs=None, tb=None, now=None, cluster=None):
    h = {"events": events, "recording_since": rs, "covered_since": cs, "truncated_before": tb}
    if now is not None:
        h["now"] = now
    if cluster is not None:
        h["cluster"] = cluster
    return h
def case(name, before, histories, after, saves, now=N, after_all=None, after_other=None, stored=None):
    c = {"name": name, "now": now, "before": before, "histories": histories, "after": after, "saves": saves}
    if after_all is not None:
        c["after_all"] = after_all
    if after_other is not None:
        c["after_other"] = after_other
    if stored is not None:
        c["stored"] = stored
    return c
def marker(t, merged, cluster=None):
    return en("agent-history-start", t, "agentHistoryStart", merged_at=merged, cluster=cluster)
def srt(entries):
    return sorted(entries, key=lambda e: (e["time"], e["id"]), reverse=True)

cases = []
T = N - 600
# 1 zwei Replikas, gleicher Wechsel, verschiedene Gründe
cases.append(case("replicas-same-change-union-of-reasons", [],
  [hist([ev("aaaa", T, "green", "yellow", crash=[("ns", "web", 3)])]),
   hist([ev("bbbb", T + 7, "green", "yellow", crash=[("ns", "db", 1)])])],
  [en("aaaa", T, "colorChange", "green", "yellow", ["ns/web (3×)", "ns/db (1×)"])], 2))
cases.append(case("replicas-later-first-keeps-earlier-id", [],
  [hist([ev("bbbb", T + 7, "green", "yellow", nodes=["node-b"])]),
   hist([ev("aaaa", T, "green", "yellow", nodes=["node-a"])])],
  [en("aaaa", T, "colorChange", "green", "yellow", ["node-a", "node-b"])], 2))
cases.append(case("replicas-same-pod-other-counter-is-not-added", [],
  [hist([ev("aaaa", T, "green", "red", crash=[("ns", "web", 3)], stuck=[("ns", "x", "ErrImagePull")])]),
   hist([ev("bbbb", T + 5, "green", "red", crash=[("ns", "web", 5)], stuck=[("ns", "x", "ImagePullBackOff")])])],
  [en("aaaa", T, "colorChange", "green", "red", ["ns/web (3×)", "ns/x [ErrImagePull]"])], 1))
cases.append(case("replicas-remainder-shrinks", [],
  [hist([ev("aaaa", T, "green", "red", crash=[("ns", "a1", 1), ("ns", "a2", 1)], pc=6)]),
   hist([ev("bbbb", T + 3, "green", "red", crash=[("ns", "b1", 1), ("ns", "b2", 1)], pc=6)])],
  [en("aaaa", T, "colorChange", "green", "red", ["ns/a1 (1×)", "ns/a2 (1×)", "ns/b1 (1×)", "ns/b2 (1×)", "+2"])], 2))
cases.append(case("replicas-different-change-is-two-entries", [],
  [hist([ev("aaaa", T, "green", "yellow"), ev("bbbb", T + 10, "green", "red")])],
  [en("bbbb", T + 10, "colorChange", "green", "red"), en("aaaa", T, "colorChange", "green", "yellow")], 1))
cases.append(case("replicas-beyond-window-is-two-entries", [],
  [hist([ev("aaaa", T, "green", "yellow"), ev("bbbb", T + 121, "green", "yellow")])],
  [en("bbbb", T + 121, "colorChange", "green", "yellow"), en("aaaa", T, "colorChange", "green", "yellow")], 1))
cases.append(case("flapping-is-kept", [],
  [hist([ev("a001", T, "green", "yellow"), ev("a002", T + 30, "yellow", "green"), ev("a003", T + 60, "green", "yellow")])],
  [en("a003", T + 60, "colorChange", "green", "yellow"), en("a002", T + 30, "colorChange", "yellow", "green"), en("a001", T, "colorChange", "green", "yellow")], 1))
# 2 über 60 Gründe
nodes20 = ["node-%02d" % i for i in range(1, 21)]
crash20 = [("ns", "p%02d" % i, 1) for i in range(1, 21)]
stuck20 = [("ns", "s%02d" % i, "ImagePullBackOff") for i in range(1, 21)]
r60 = nodes20 + ["ns/p%02d (1×)" % i for i in range(1, 21)] + ["ns/s%02d [ImagePullBackOff]" % i for i in range(1, 21)]
cases.append(case("replicas-over-60-reasons-keep-remainder", [],
  [hist([ev("aaaa", T, "green", "red", nodes=nodes20, crash=crash20, stuck=stuck20)]),
   hist([ev("bbbb", T + 4, "green", "red", crash=[("ns", "x1", 1), ("ns", "x2", 2), ("ns", "x3", 3)])])],
  [en("aaaa", T, "colorChange", "green", "red", r60 + ["+3"])], 2))
cases.append(case("replicas-over-60-reasons-twice-no-second-save", [],
  [hist([ev("aaaa", T, "green", "red", nodes=nodes20, crash=crash20, stuck=stuck20)]),
   hist([ev("bbbb", T + 4, "green", "red", crash=[("ns", "x1", 1), ("ns", "x2", 2), ("ns", "x3", 3)])]),
   hist([ev("bbbb", T + 4, "green", "red", crash=[("ns", "x1", 1), ("ns", "x2", 2), ("ns", "x3", 3)])]),
   hist([ev("aaaa", T, "green", "red", nodes=nodes20, crash=crash20, stuck=stuck20)])],
  [en("aaaa", T, "colorChange", "green", "red", r60 + ["+3"])], 2))
cases.append(case("per-event-limits-20-each-and-one-remainder", [],
  [hist([ev("aaaa", T, "green", "red", nodes=["n%02d" % i for i in range(1, 26)],
            crash=[("ns", "c%02d" % i, 1) for i in range(1, 26)], pc=25,
            stuck=[("ns", "s%02d" % i, "Pending") for i in range(1, 23)], ps=22)])],
  [en("aaaa", T, "colorChange", "green", "red",
      ["n%02d" % i for i in range(1, 21)] + ["ns/c%02d (1×)" % i for i in range(1, 21)] +
      ["ns/s%02d [Pending]" % i for i in range(1, 21)] + ["+7"])], 1))
# 3 dieselbe Antwort zweimal
h = hist([ev("aaaa", T, "green", "yellow", crash=[("ns", "web", 3)])], rs=N - 3600)
cases.append(case("same-response-twice-saves-once", [], [h, h, h],
  [en("aaaa", T, "colorChange", "green", "yellow", ["ns/web (3×)"]), marker(N - 3600, N)], 1))
# 4 Node-Dubletten
cases.append(case("node-replica-within-120s-is-one-entry", [],
  [hist([ne("9001", N - 500, "lost", "node-a"), ne("9002", N - 400, "lost", "node-a")])],
  [en("9001", N - 500, "nodeLost", reasons=["node-a"])], 1))
cases.append(case("node-replica-beyond-120s-is-two-entries", [],
  [hist([ne("9003", N - 500, "lost", "node-a"), ne("9004", N - 300, "lost", "node-a")])],
  [en("9004", N - 300, "nodeLost", reasons=["node-a"]), en("9003", N - 500, "nodeLost", reasons=["node-a"])], 1))
cases.append(case("node-replica-earlier-replaces-later", [],
  [hist([ne("9002", N - 400, "lost", "node-a")]), hist([ne("9001", N - 500, "lost", "node-a")])],
  [en("9001", N - 500, "nodeLost", reasons=["node-a"])], 2))
cases.append(case("node-flap-is-kept", [],
  [hist([ne("9001", N - 500, "lost", "node-a"), ne("9002", N - 450, "joined", "node-a"), ne("9003", N - 400, "lost", "node-a")])],
  [en("9003", N - 400, "nodeLost", reasons=["node-a"]), en("9002", N - 450, "nodeJoined", reasons=["node-a"]), en("9001", N - 500, "nodeLost", reasons=["node-a"])], 1))
cases.append(case("node-other-names-are-not-duplicates", [],
  [hist([ne("9001", N - 500, "lost", "node-a"), ne("9002", N - 490, "lost", "node-b")])],
  [en("9002", N - 490, "nodeLost", reasons=["node-b"]), en("9001", N - 500, "nodeLost", reasons=["node-a"])], 1))
# 5 Node-Arten
cases.append(case("node-kinds-and-unknown-kind", [],
  [hist([ne("e001", N - 6000, "lost", "n-lost"), ne("e002", N - 5000, "removed", "n-auto", "autoscaler"),
         ne("e003", N - 4000, "removed", "n-maint", "maintenance"), ne("e004", N - 3000, "removed", "n-other", "something"),
         ne("e005", N - 2000, "removed", "n-noreason"), ne("e006", N - 1000, "joined", "n-joined", "x"),
         ne("e007", N - 500, "weird", "n-unknown"), ne("e008", N - 400, "", "n-empty-kind")])],
  [en("e008", N - 400, "nodeChanged", reasons=["n-empty-kind"]), en("e007", N - 500, "nodeChanged", reasons=["n-unknown"]),
   en("e006", N - 1000, "nodeJoined", reasons=["n-joined"]), en("e005", N - 2000, "nodeRemoved", reasons=["n-noreason"]),
   en("e004", N - 3000, "nodeRemoved", reasons=["n-other"]), en("e003", N - 4000, "nodeRemovedMaintenance", reasons=["n-maint"]),
   en("e002", N - 5000, "nodeRemovedAutoscaler", reasons=["n-auto"]), en("e001", N - 6000, "nodeLost", reasons=["n-lost"])], 1))
# 6/7/8 Marken, Lücke, Abschneiden
old_marker = marker(N - 7200, N - 3600)
cases.append(case("gap-when-recording-since-after-last-merge", [old_marker],
  [hist([], rs=N - 1800)],
  [marker(N - 1800, N), en("*", N - 1800, "historyGap")], 1))
cases.append(case("no-gap-when-covered-since-before", [old_marker],
  [hist([], rs=N - 1800, cs=N - 5000)],
  [marker(N - 7200, N)], 1))
cases.append(case("no-gap-within-120s-of-last-merge", [old_marker],
  [hist([], rs=N - 3600 + 100)],
  [marker(N - 7200, N)], 1))
cases.append(case("truncated-without-gap", [old_marker],
  [hist([], rs=N - 7000, tb=N - 1800)],
  [marker(N - 1800, N), en("*", N - 1800, "historyTruncated")], 1))
cases.append(case("gap-wins-over-truncated", [old_marker],
  [hist([], rs=N - 1800, tb=N - 900)],
  [marker(N - 1800, N), en("*", N - 1800, "historyGap")], 1))
cases.append(case("truncated-with-covered-since-and-no-gap", [old_marker],
  [hist([], rs=N - 1800, cs=N - 5000, tb=N - 1800)],
  [marker(N - 1800, N), en("*", N - 1800, "historyTruncated")], 1))
cases.append(case("truncated-before-old-merge-is-not-a-hole", [old_marker],
  [hist([], rs=N - 7000, tb=N - 3600 + 100)],
  [marker(N - 7200, N)], 1))
cases.append(case("marker-created-from-recording-since", [],
  [hist([], rs=N - 3600)], [marker(N - 3600, N)], 1))
cases.append(case("marker-created-from-covered-since-and-truncated", [],
  [hist([], rs=N - 3600, cs=N - 5000, tb=N - 4000)], [marker(N - 4000, N)], 1))
cases.append(case("marker-moves-back-to-earlier-recording-since", [marker(N - 3600, N - 100)],
  [hist([], rs=N - 7200)], [marker(N - 7200, N)], 1))
cases.append(case("marker-merged-at-fresh-is-not-saved-again", [marker(N - 3600, N - 100)],
  [hist([], rs=N - 3600)], [marker(N - 3600, N - 100)], 0))
cases.append(case("marker-merged-at-stale-is-saved", [marker(N - 3600, N - 600)],
  [hist([], rs=N - 3600)], [marker(N - 3600, N)], 1))
cases.append(case("recording-since-older-than-7-days-makes-no-marker", [],
  [hist([], rs=N - 8 * DAY)], [], 0))
cases.append(case("recording-since-in-future-makes-no-marker", [],
  [hist([], rs=N + 600)], [], 0))
# 9 Zukunft
cases.append(case("future-agent-time-beyond-300s-is-dropped", [],
  [hist([ev("f001", N + 600, "green", "red"), ev("f002", N + 300, "green", "yellow"), ev("f003", N + 301, "yellow", "red")])],
  [en("f002", N + 300, "colorChange", "green", "yellow")], 1, ))
cases.append(case("future-event-in-skew-keeps-entry-shown", [],
  [hist([ev("f002", N + 200, "green", "yellow")])],
  [en("f002", N + 200, "colorChange", "green", "yellow")], 1))
# 10 Säuberung
cases.append(case("control-format-and-bidi-characters-are-removed", [],
  [hist([ev("c001", T, "green", "red",
            nodes=["bad\u202ename", "\u200b\u061c", "+5", "a\nb", "x\u0378\ue000\U000e0041y", "\ufeffz\u2060"],
            crash=[("ns\u202e", "po\u200bd", 2), ("n\ts", "neg", -3)],
            stuck=[("ns", "st", "Image[Pull]\u200bBack\x1b[0mOff")]),
        ne("c002", T + 10, "lost", "node\u202e-a\u200b\u061c\ufeff"),
        ne("c003", T + 20, "lost", "\u200b\u202e"),
        ne("c004", T + 30, "joined", "  a \u00a0 b\u2003\u3000c  ")])],
  [en("c004", T + 30, "nodeJoined", reasons=["a b c"]), en("c003", T + 20, "nodeLost", reasons=["–"]),
   en("c002", T + 10, "nodeLost", reasons=["node-a"]),
   en("c001", T, "colorChange", "green", "red",
      ["badname", "ab", "xy", "z", "ns/pod (2×)", "ns/neg (0×)", "ns/st [ImagePullBack[0mOff]".replace("[0m", "0m")])], 1))
# 11 Längen
cases.append(case("field-lengths-are-capped", [],
  [hist([ev("d001", T, "green", "red", nodes=["a" * 300], crash=[("n" * 300, "p" * 300, 1)],
            stuck=[("ns", "s", "R" * 100)]),
         ne("d002", T + 10, "lost", "e" + "\u0301" * 300),
         ne("d003", T + 20, "lost", "b" * 253),
         ne("d004", T + 30, "lost", "😀" * 300)])],
  [en("d004", T + 30, "nodeLost", reasons=["😀" * 253]), en("d003", T + 20, "nodeLost", reasons=["b" * 253]),
   en("d002", T + 10, "nodeLost", reasons=["e" + "\u0301" * 252]),
   en("d001", T, "colorChange", "green", "red",
      ["a" * 253, "n" * 253 + "/" + "p" * 253 + " (1×)", "ns/s [" + "R" * 64 + "]"])], 1))
cases.append(case("clean-reads-at-most-4-times-the-limit", [],
  [hist([ne("d001", T, "lost", "\u200b" * 1012 + "x"), ne("d002", T + 10, "lost", "\u200b" * 1011 + "x")])],
  [en("d002", T + 10, "nodeLost", reasons=["x"]), en("d001", T, "nodeLost", reasons=["–"])], 1))
# ids und Farben
cases.append(case("invalid-ids-and-unknown-from-are-dropped", [],
  [hist([ev("", T, "green", "red"), ev("AB12", T + 1, "green", "red"), ev("xyz", T + 2, "green", "red"),
         ev("a" * 65, T + 3, "green", "red"), ev("a" * 64, T + 4, "green", "red"),
         ev("0a01", T + 5, "unspecified", "green"), ev("0a02", T + 6, "green", "unspecified"),
         ev("0a03", T + 7, "yellow", "red")])],
  [en("0a03", T + 7, "colorChange", "yellow", "red"), en("0a02", T + 6, "colorChange", "green", "grey"),
   en("a" * 64, T + 4, "colorChange", "green", "red")], 1))
evs = [ev("%04x" % (0x1000 + k), N - 200000 + k * 300, "green" if k % 2 == 0 else "yellow", "yellow" if k % 2 == 0 else "green")
       for k in range(201)]
cases.append(case("only-200-events-per-response-are-read", [], [hist(evs)],
  srt([en(e["id"], e["time"], "colorChange", e["from"], e["to"]) for e in evs[:200]]), 1))
# Grenzen, 7 Tage
before = []
for i in range(205):
    before.append(en("%04x" % (0x2000 + i), N - 1000 - i * 200, "colorChange", "green" if i % 2 else "yellow", "red" if i % 2 else "green"))
for i in range(105):
    before.append(en("app%03d" % i, N - 1005 - i * 200, "connectionLost" if i % 2 else "connectionRestored"))
for i in range(105):
    before.append(en("%04x" % (0x3000 + i), N - 1010 - i * 200, "nodeLost", reasons=["node-%03d" % i]))
new = ev("ffff", N - 10, "green", "red")
after = [en("ffff", N - 10, "colorChange", "green", "red")] + before[:199] + before[205:305] + before[310:410]
cases.append(case("limits-200-colors-100-app-100-nodes-do-not-evict-each-other", before, [hist([new])], srt(after), 1))
cut = N - 7 * DAY
cases.append(case("seven-day-limit-keeps-exactly-the-cutoff",
  [en("c0ff", cut, "colorChange", "green", "red"), en("c0fe", cut - 1, "colorChange", "green", "red"),
   en("a0ff", cut, "connectionLost"), en("a0fe", cut - 1, "connectionRestored"),
   en("b0ff", cut, "nodeLost", reasons=["n"]), en("b0fe", cut - 1, "nodeLost", reasons=["m"])],
  [hist([ev("1111", N - 100, "green", "yellow"), ev("2222", cut - 5, "green", "yellow")])],
  [en("1111", N - 100, "colorChange", "green", "yellow"), en("c0ff", cut, "colorChange", "green", "red"),
   en("a0ff", cut, "connectionLost"), en("b0ff", cut, "nodeLost", reasons=["n"])], 1))
cases.append(case("same-id-twice-is-ignored-even-with-other-reasons",
  [en("aaaa", T, "colorChange", "green", "yellow", ["ns/old (1×)"])],
  [hist([ev("aaaa", T, "green", "yellow", crash=[("ns", "new", 9)])])],
  [en("aaaa", T, "colorChange", "green", "yellow", ["ns/old (1×)"])], 0))

# --- Runde 2: gleiche Skalar-Semantik (U+0301 nach [ ] / +), grau, Uhr je Abruf, Nachkommastellen,
# mehrere Cluster, Marken ohne mergedAt, Grenzen von coveredSince/truncatedBefore, Stand der Ablage ---
M = "\u0301"
cases.append(case("scalar-bracket-removal-with-combining-marks", [],
  [hist([ev("5c01", T, "green", "red", stuck=[("ns", "p", "Image[" + M + "Pull]" + M + "Back")])])],
  [en("5c01", T, "colorChange", "green", "red", ["ns/p [Image" + M + "Pull" + M + "Back]"])], 1))
cases.append(case("scalar-plus-prefix-with-combining-mark-is-reserved", [],
  [hist([ev("5c02", T, "green", "red", nodes=["+" + M + "x", "node-a", "+5"])])],
  [en("5c02", T, "colorChange", "green", "red", ["node-a"])], 1))
cases.append(case("scalar-slash-with-combining-mark-is-still-a-pod", [],
  [hist([ev("5c03", T, "green", "red", crash=[("ns", M + "web", 3)])]),
   hist([ev("5c04", T + 7, "green", "red", crash=[("ns", M + "web", 5)])])],
  [en("5c03", T, "colorChange", "green", "red", ["ns/" + M + "web (3\u00d7)"])], 1))
cases.append(case("scalar-space-bracket-with-combining-mark-is-still-stuck", [],
  [hist([ev("5c05", T, "green", "red", stuck=[("ns", "p", M + "Pending")])]),
   hist([ev("5c06", T + 5, "green", "red", stuck=[("ns", "p", "Other")])])],
  [en("5c05", T, "colorChange", "green", "red", ["ns/p [" + M + "Pending]"])], 1))
cases.append(case("from-grey-and-from-unspecified-are-dropped", [],
  [hist([ev("9a01", T, "grey", "red"), ev("9a02", T + 1, "green", "grey"), ev("9a03", T + 2, "yellow", "red"),
         ev("9a04", T + 3, "unspecified", "red")])],
  [en("9a03", T + 2, "colorChange", "yellow", "red"), en("9a02", T + 1, "colorChange", "green", "grey")], 1))
# Uhr je Abruf
cases.append(case("second-fetch-after-120s-shows-gap",  [],
  [hist([], rs=N - 3600), hist([], rs=N + 150, now=N + 200)],
  [marker(N + 150, N + 200), en("*", N + 150, "historyGap")], 2,
  stored=[marker(N + 150, N + 200), en("*", N + 150, "historyGap")]))
cases.append(case("merged-at-ages-within-one-session", [],
  [hist([], rs=N - 3600), hist([], rs=N - 3600, now=N + 300), hist([], rs=N - 3600, now=N + 700)],
  [marker(N - 3600, N + 700)], 2, stored=[marker(N - 3600, N + 700)]))
cases.append(case("in-session-merge-is-more-exact-than-stored-merged-at", [],
  [hist([], rs=N - 3600), hist([], rs=N - 3600, now=N + 500), hist([], rs=N + 530, now=N + 560)],
  [marker(N - 3600, N)], 1, stored=[marker(N - 3600, N)]))
# Nachkommastellen
NS = N + 0.5
cases.append(case("sub-second-times-merge-by-exact-distance", [],
  [hist([ev("5b01", T + 0.5, "green", "yellow"), ev("5b02", T + 120.25, "green", "yellow"),
         ev("5b03", T + 300.25, "green", "red"), ev("5b04", T + 420.5, "green", "red")], rs=N - 3600.75)],
  [en("5b04", T + 420.5, "colorChange", "green", "red"), en("5b03", T + 300.25, "colorChange", "green", "red"),
   en("5b01", T + 0.5, "colorChange", "green", "yellow"), marker(N - 3600.75, NS)], 1, now=NS))
cutn = NS - 7 * DAY
cases.append(case("sub-second-seven-day-limit",
  [en("c0ff", cutn, "colorChange", "green", "red"), en("c0fe", cutn - 0.25, "colorChange", "green", "red"),
   en("a0ff", cutn, "connectionLost"), en("a0fe", cutn - 0.25, "connectionRestored")],
  [hist([ev("1111", NS - 100, "green", "yellow")])],
  [en("1111", NS - 100, "colorChange", "green", "yellow"), en("c0ff", cutn, "colorChange", "green", "red"),
   en("a0ff", cutn, "connectionLost")], 1, now=NS))
# mehrere Cluster
cases.append(case("two-clusters-are-kept-apart",
  [en("app1", N - 5000, "connectionLost", cluster=CL2)],
  [hist([ev("aaaa", T, "green", "yellow", crash=[("ns", "web", 3)]), ev("cccc", T + 15, "green", "red")], rs=N - 3600),
   hist([ev("aaaa", T + 10, "green", "red"), ev("bbbb", T + 30, "green", "red", crash=[("ns", "db", 1)])], rs=N - 7200, cluster=CL2)],
  [en("cccc", T + 15, "colorChange", "green", "red"), en("aaaa", T, "colorChange", "green", "yellow", ["ns/web (3\u00d7)"]),
   marker(N - 3600, N)], 2,
  after_all=[en("cccc", T + 15, "colorChange", "green", "red"),
             en("aaaa", T + 10, "colorChange", "green", "red", ["ns/db (1\u00d7)"], cluster=CL2),
             en("aaaa", T, "colorChange", "green", "yellow", ["ns/web (3\u00d7)"]),
             marker(N - 3600, N), en("app1", N - 5000, "connectionLost", cluster=CL2), marker(N - 7200, N, cluster=CL2)],
  after_other=[en("aaaa", T + 10, "colorChange", "green", "red", ["ns/db (1\u00d7)"], cluster=CL2),
               en("app1", N - 5000, "connectionLost", cluster=CL2), marker(N - 7200, N, cluster=CL2)]))
# Marken ohne mergedAt (alter Speicher)
cases.append(case("marker-without-merged-at-gets-one", [marker(N - 3600, None)],
  [hist([], rs=N - 3600)], [marker(N - 3600, N)], 1, stored=[marker(N - 3600, N)]))
cases.append(case("marker-without-merged-at-has-no-gap-check", [marker(N - 7200, None)],
  [hist([], rs=N - 1800)], [marker(N - 7200, N)], 1, stored=[marker(N - 7200, N)]))
cases.append(case("marker-without-merged-at-older-than-7-days-is-dropped",
  [marker(N - 8 * DAY, None)], [hist([ev("1111", N - 100, "green", "yellow")])],
  [en("1111", N - 100, "colorChange", "green", "yellow")], 1,
  stored=[en("1111", N - 100, "colorChange", "green", "yellow")]))
# coveredSince / truncatedBefore
cases.append(case("covered-since-older-than-max-age-hides-valid-recording-since", [],
  [hist([], rs=N - 3600, cs=N - 8 * DAY)], [], 0, stored=[]))
cases.append(case("covered-since-older-than-max-age-makes-no-gap", [old_marker],
  [hist([], rs=N - 1800, cs=N - 8 * DAY)], [marker(N - 7200, N)], 1, stored=[marker(N - 7200, N)]))
cases.append(case("truncated-before-beyond-skew-is-ignored", [old_marker],
  [hist([], rs=N - 7000, tb=N + 600)], [marker(N - 7200, N)], 1, stored=[marker(N - 7200, N)]))
cases.append(case("truncated-before-in-skew-future-makes-entry", [old_marker],
  [hist([], rs=N - 7000, tb=N + 200)],
  [marker(N + 200, N), en("*", N + 200, "historyTruncated")], 1))
# Stand der Ablage
stale8 = marker(N - 8 * DAY, N - 100)
cases.append(case("stored-marker-older-than-7-days-with-fresh-merged-at-is-hidden-but-kept", [stale8],
  [hist([])], [], 0, stored=[stale8]))
cases.append(case("stored-marker-older-than-7-days-is-kept-and-refreshed", [stale8],
  [hist([ev("1111", N - 100, "green", "yellow")])],
  [en("1111", N - 100, "colorChange", "green", "yellow")], 1,
  stored=[en("1111", N - 100, "colorChange", "green", "yellow"), marker(N - 8 * DAY, N)]))

for c in cases:
    for k in ("after_all", "after_other", "stored"):
        if k in c:
            c[k] = srt(c[k])
    c["after"] = srt(c["after"]) if c["after"] and c["after"][0]["id"] != "*" else c["after"]
# Stabile Reihenfolge der Erwartung: Zeit absteigend, bei Gleichstand ID absteigend ("*" = zufällige UUID, groß)
import os
out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "merge.json")
with open(out, "w") as f:
    f.write('{"cluster":%s,"cluster2":%s,"cases":[\n' % (json.dumps(CL), json.dumps(CL2)))
    f.write(",\n".join(json.dumps(c, ensure_ascii=True, separators=(",", ":")) for c in cases))
    f.write("\n]}\n")
