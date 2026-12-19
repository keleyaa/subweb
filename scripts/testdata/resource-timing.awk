# Compare matching timing samples from three fresh test processes.
FNR == 1 { run++ }
/r5[3-5]_timing_ns=/ {
  elapsed = limit = -1
  for (i = 1; i <= NF; i++) {
    if ($i ~ /^r5[3-5]_timing_ns=[0-9]+$/) {
      split($i, value, "=")
      metric = value[1]
      elapsed = value[2] + 0
    }
    if ($i ~ /^limit_ns=[0-9]+$/) {
      split($i, value, "=")
      limit = value[2] + 0
    }
  }
  sample = ++counts[run]
  if (elapsed < 0 || limit <= 0 || run > 3 ||
      run > 1 && (limits[sample] != limit || metrics[sample] != metric)) {
    print "invalid resource timing sample"
    failed = 1
    exit 1
  }
  times[sample, run] = elapsed
  limits[sample] = limit
  metrics[sample] = metric
}
END {
  if (failed) exit 1
  if (run != 3 || counts[1] == 0 || counts[1] != counts[2] || counts[1] != counts[3]) {
    print "resource timing requires three complete matching runs"
    exit 1
  }
  for (sample = 1; sample <= counts[1]; sample++) {
    a = times[sample, 1]
    b = times[sample, 2]
    c = times[sample, 3]
    if (a > b) { swap = a; a = b; b = swap }
    if (b > c) { swap = b; b = c; c = swap }
    if (a > b) b = a
    printf "median case=%d %s=%.0f limit_ns=%.0f\n", sample, metrics[sample], b, limits[sample]
    if (b >= limits[sample]) {
      print "resource timing median exceeded the limit"
      exit 1
    }
  }
}
