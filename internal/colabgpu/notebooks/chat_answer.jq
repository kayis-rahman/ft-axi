# llama-server's streamed reply, or its error body, as "@fm KIND BASE64" lines.
def rec($kind; $value): "@fm \($kind) \($value | @base64)";
inputs
| rtrimstr("\r")
| sub("^(data|error): "; "")
| select(startswith("{"))
| fromjson
| if .error or .code then (.error // .) | rec("error"; "\(.type // ""): \(.message // tostring)")
  else
    .choices[0] // empty
    | (.delta.content // empty | select(. != "") | rec("text"; .)),
      (.finish_reason // empty | rec("end"; .))
  end
