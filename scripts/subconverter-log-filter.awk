function redact_uris(text, match_text, replacement) {
  while (match(text, /[[:alpha:]][[:alnum:]+.-]*:\/\/[^[:space:]'"<>]+/)) {
    match_text = substr(text, RSTART, RLENGTH);
    replacement = "[redacted-uri]";
    text = substr(text, 1, RSTART - 1) replacement substr(text, RSTART + RLENGTH);
  }
  return text;
}

function redact_encoded_uris(text, match_text, replacement) {
  while (match(text, /[[:alpha:]][[:alnum:]+.-]*%3[Aa]%2[Ff]%2[Ff][^[:space:]'"<>]+/)) {
    match_text = substr(text, RSTART, RLENGTH);
    replacement = "[redacted-uri]";
    text = substr(text, 1, RSTART - 1) replacement substr(text, RSTART + RLENGTH);
  }
  return text;
}

function redact_request_sources(text, match_text, equals, prefix) {
  # 值字符类排除方括号是有意的：redact_encoded_uris/redact_uris 产出的
  # "[redacted-uri]" 占位符含方括号，若再次匹配会把占位符重写成
  # "[redacted]" 并陷入替换前后不变的死循环。含方括号的完整 URI（如
  # sub://host[1]）已由 URI 级脱敏整体覆盖；裸方括号的非 URI 片段残留
  # 属可接受的单行过滤器边界。跨行值不在范围内。
  while (match(text, /(^|[?&[:space:]])(url|link|subscription|subscription_url|sub_url|source)=[^[:space:]'"<>\[\]]+/)) {
    match_text = substr(text, RSTART, RLENGTH);
    equals = index(match_text, "=");
    prefix = substr(match_text, 1, equals);
    text = substr(text, 1, RSTART - 1) prefix "[redacted]" substr(text, RSTART + RLENGTH);
  }
  return text;
}

function retryable_egress_signature(text) {
  if (text !~ /出站请求遇到可恢复网络错误/) return "";
  if (!match(text, /code=[0-9]+/)) return "";
  return substr(text, RSTART, RLENGTH);
}

function retryable_egress_prefix(text, marker_position) {
  marker_position = index(text, "[WARN]");
  if (marker_position <= 1) return "";
  return substr(text, 1, marker_position - 1);
}

function flush_retryable_burst() {
  if (retryable_count > 1) {
    print retryable_prefix "[INFO] SubConverter log filter: suppressed " (retryable_count - 1) " repeated retryable egress warnings (" retryable_signature ")";
    fflush();
  }
  retryable_signature = "";
  retryable_prefix = "";
  retryable_count = 0;
}

{
  # 容器健康检查每 30 秒探测一次 /healthz。该探测属于噪音，不进入日志；
  # 真实 /sub 请求仍在 info 级别正常记录。
  if (index($0, "path=/healthz") > 0) next;

  line = redact_encoded_uris($0);
  line = redact_uris(line);
  line = redact_request_sources(line);
  gsub(/[Aa][Uu][Tt][Hh][Oo][Rr][Ii][Zz][Aa][Tt][Ii][Oo][Nn]:[[:space:]]*[^[:space:]'"<>]+([[:space:]]+[^[:space:]'"<>]+)?/, "Authorization: [redacted]", line);
  gsub(/[Pp][Rr][Oo][Xx][Yy]-[Aa][Uu][Tt][Hh][Oo][Rr][Ii][Zz][Aa][Tt][Ii][Oo][Nn]:[[:space:]]*[^[:space:]'"<>]+([[:space:]]+[^[:space:]'"<>]+)?/, "Proxy-Authorization: [redacted]", line);
  gsub(/[Ss][Ee][Tt]-[Cc][Oo][Oo][Kk][Ii][Ee]:[[:space:]]*[^\r\n'"<>]+/, "Set-Cookie: [redacted]", line);
  gsub(/[Cc][Oo][Oo][Kk][Ii][Ee]:[[:space:]]*[^\r\n'"<>]+/, "Cookie: [redacted]", line);

  signature = retryable_egress_signature(line);
  if (signature != "" && signature == retryable_signature) {
    retryable_count++;
    next;
  }
  flush_retryable_burst();
  print line;
  fflush();
  if (signature != "") {
    retryable_signature = signature;
    retryable_prefix = retryable_egress_prefix(line);
    retryable_count = 1;
  }
}

END {
  flush_retryable_burst();
}
