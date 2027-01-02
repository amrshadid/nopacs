# SPDX-License-Identifier: Apache-2.0
"""The self-test of face_rate: the reading, the counting and the refusals to
count, on made input. Standard library only."""

import io
import os
import tarfile
import tempfile

from nopacs_scripts.checks import face_rate as rate
from nopacs_scripts.report import Failure


def expect(condition, what):
    if not condition:
        raise Failure("face-rate self-test: " + what)


def failing(call):
    try:
        call()
    except Failure:
        return True
    return False


class Reply(io.BytesIO):
    def __init__(self, data, status, headers):
        super().__init__(data)
        self.status, self.headers = status, headers


def server(data, cut):
    """An opener over data that sends at most cut bytes an answer."""

    def opener(request, timeout):
        offset = int(request.get_header("Range", "bytes=0-")[6:-1])
        headers = {"Content-Range": "bytes %d-%d/%d" % (offset, len(data) - 1, len(data))} if offset else {
            "Content-Length": str(len(data))}
        return Reply(data[offset:offset + cut], 206 if offset else 200, headers)

    return opener


def archive(names):
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w") as tar:
        for name in names:
            body = name.encode() * 100
            info = tarfile.TarInfo(name)
            info.size = len(body)
            tar.addfile(info, io.BytesIO(body))
    return buf.getvalue()


def reading():
    names = ["IXI%03d-Guys-0001-T1.nii.gz" % i for i in range(5)]
    data = archive(names)
    quiet = {"sleep": lambda s: None}
    seen = []
    with tempfile.TemporaryDirectory() as d:
        for part in range(2):
            source = rate.Resumed("http://x/", len(data), opener=server(data, 700), **quiet)
            listed, kept = rate.keep_part(source, part, 2, d)
            expect(source.offset == len(data) and len(listed) == 5, "a broken transfer was not continued to its end")
            seen += [os.path.basename(p) for p in kept]
        expect(sorted(seen) == names, "the parts do not share out every scan once")
        short = rate.Resumed("http://x/", len(data), tries=3, opener=server(data[:len(data) // 2], 700), **quiet)
        expect(failing(lambda: rate.keep_part(short, 0, 2, d)), "a short download passed")


def doc(part, names, results=None, complete=True):
    mine = names[part::2]
    return {"contrast": "T1", "part": part, "parts": 2, "complete": complete, "processor": "p", "archive_names": names,
            "results": results if results is not None else [{"name": n, "result": "defaced", "reason": ""} for n in mine]}


def counting():
    names = ["IXI%03d-%s-0001-T1" % (i, rate.SITES[i % 3]) for i in range(100)]
    whole = [doc(0, names), doc(1, names)]
    results, problems = rate.merge(whole, 2)
    expect(not problems and len(results) == 100, "a whole run was not taken: %s" % problems)
    for broken, what in (([whole[0]], "a missing part"), ([whole[0], doc(1, names, complete=False)], "an unfinished part"),
                         ([whole[0], doc(1, names, results=whole[1]["results"][:-1])], "a scan with no result"),
                         ([whole[0], doc(1, names[:-2])], "a shorter list in one part"),
                         ([whole[0], doc(1, names, results=whole[1]["results"][:-1] + [
                             {"name": names[-1], "result": "error", "error": "x"}])], "an error")):
        expect(rate.merge(broken, 2)[1], what + " was counted")
    results[0].update(result="refused", reason="fit_too_poor")
    found = rate.numbers(results)
    expect(found["refused"] == 1 and found["share"] == 0.01 and found["reasons"]["fit_too_poor"]["Guys"] == 1, str(found))
    low, high = rate.wilson(12, 581)
    # The interval of 12 of 581, computed by hand from the score formula.
    expect(abs(low - 0.0119) < 0.0005 and abs(high - 0.0357) < 0.0005, "interval %f %f" % (low, high))


def verdicts():
    held = {"reason": "QUARANTINE_REASON_DEFACE_FAILED", "details": {"cause": "no_head"}}
    expect(rate.outcome({"series": None, "held": [held, held]}) == (False, "no_head", {}), "a held series")
    expect(rate.outcome({"series": {"defacing": {"defaced": True, "voxelsChanged": "7"}}, "held": []})[2]
           ["voxels_changed"] == 7, "a defaced series")
    expect(rate.outcome({"series": {"defacing": {"reason": "not_a_head"}}, "held": []})[:2] == (False, "not_a_head"),
           "a series archived with its face")
    other = {"reason": "QUARANTINE_REASON_CHECK_FAILED", "details": {}}
    for got in ({"series": None, "held": [other]}, {"series": {}, "held": []}, {"series": None, "held": [held, other]}):
        expect(failing(lambda: rate.outcome(got)), "no verdict counted as one: %s" % got)


def self_test():
    reading()
    counting()
    verdicts()
    print("face-rate self-test passed")
    return 0
