# Cage command parser. Reads one request per line on stdin: the base64 of a
# UTF-8 PowerShell command. Writes one line of JSON per request: the
# command's syntax tree as PowerShell's own parser sees it, or its parse
# errors. Nothing in the command is run. Output is plain ASCII.
$ErrorActionPreference = 'Stop'
$astType = [System.Management.Automation.Language.Ast]
$props = @{}
$sb = New-Object System.Text.StringBuilder

function Str([string]$s) {
  [void]$sb.Append('"')
  foreach ($ch in $s.ToCharArray()) {
    $code = [int]$ch
    if ($ch -eq '"') { [void]$sb.Append('\"') }
    elseif ($ch -eq '\') { [void]$sb.Append('\\') }
    elseif ($code -lt 32 -or $code -gt 126) { [void]$sb.Append('\u').Append($code.ToString('x4')) }
    else { [void]$sb.Append($ch) }
  }
  [void]$sb.Append('"')
}

function PropsOf($type) {
  $list = $props[$type]
  if ($null -eq $list) {
    $list = @($type.GetProperties() | Where-Object { $_.Name -ne 'Parent' -and $_.Name -ne 'Extent' -and $_.GetIndexParameters().Count -eq 0 })
    $props[$type] = $list
  }
  return ,$list
}

function Val($v, [int]$depth) {
  if ($depth -gt 400) { throw 'too deep' }
  if ($null -eq $v) { [void]$sb.Append('null'); return }
  if ($astType.IsInstanceOfType($v)) { Node $v $depth; return }
  if ($v -is [string]) { Str $v; return }
  if ($v -is [bool]) { if ($v) { [void]$sb.Append('true') } else { [void]$sb.Append('false') }; return }
  if ($v -is [enum]) { Str $v.ToString(); return }
  if ($v -is [int] -or $v -is [long] -or $v -is [double] -or $v -is [decimal] -or $v -is [byte] -or $v -is [single]) { Str ([string]$v); return }
  if ($v -is [char]) { Str ([string]$v); return }
  if ($v -is [System.Management.Automation.Language.ITypeName]) { [void]$sb.Append('{"t":"TypeName","FullName":'); Str $v.FullName; [void]$sb.Append('}'); return }
  if ($v -is [System.Management.Automation.VariablePath]) {
    [void]$sb.Append('{"t":"VariablePath","UserPath":'); Str $v.UserPath
    [void]$sb.Append(',"DriveName":'); if ($null -eq $v.DriveName) { [void]$sb.Append('null') } else { Str $v.DriveName }
    [void]$sb.Append('}'); return
  }
  $vt = $v.GetType()
  if ($vt.IsGenericType -and $vt.GetGenericTypeDefinition() -eq [System.Tuple`2]) {
    [void]$sb.Append('{"t":"Tuple","Item1":'); Val $v.Item1 ($depth + 1)
    [void]$sb.Append(',"Item2":'); Val $v.Item2 ($depth + 1); [void]$sb.Append('}'); return
  }
  if ($v -is [System.Collections.IEnumerable]) {
    [void]$sb.Append('[')
    $first = $true
    foreach ($e in $v) {
      if (-not $first) { [void]$sb.Append(',') }
      $first = $false
      Val $e ($depth + 1)
    }
    [void]$sb.Append(']'); return
  }
  # Anything else (types, tokens, keywords) says nothing the classifier needs.
  [void]$sb.Append('null')
}

function Node($n, [int]$depth) {
  [void]$sb.Append('{"t":'); Str $n.GetType().Name
  [void]$sb.Append(',"x":'); Str $n.Extent.Text
  foreach ($p in (PropsOf $n.GetType())) {
    $value = $null
    try { $value = $p.GetValue($n) } catch { continue }
    [void]$sb.Append(','); Str $p.Name; [void]$sb.Append(':')
    Val $value ($depth + 1)
  }
  [void]$sb.Append('}')
}

[Console]::InputEncoding = New-Object System.Text.UTF8Encoding $false
while ($true) {
  $line = [Console]::In.ReadLine()
  if ($null -eq $line) { break }
  [void]$sb.Clear()
  try {
    $text = [System.Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line.Trim()))
    $tokens = $null; $errors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseInput($text, [ref]$tokens, [ref]$errors)
    if ($errors.Count -gt 0) {
      [void]$sb.Append('{"ok":false,"errors":[')
      $first = $true
      foreach ($e in $errors) { if (-not $first) { [void]$sb.Append(',') }; $first = $false; Str $e.Message }
      [void]$sb.Append(']}')
    } else {
      [void]$sb.Append('{"ok":true,"ast":'); Node $ast 0; [void]$sb.Append('}')
    }
  } catch {
    [void]$sb.Clear(); [void]$sb.Append('{"ok":false,"errors":['); Str ('parser: ' + $_.Exception.Message); [void]$sb.Append(']}')
  }
  [Console]::Out.WriteLine($sb.ToString())
  [Console]::Out.Flush()
}
