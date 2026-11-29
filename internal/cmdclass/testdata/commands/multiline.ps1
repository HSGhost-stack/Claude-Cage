$svn = 'C:\Program Files\SVN\bin\svn.exe'
$out = & $svn status src
foreach ($line in $out) {
    if ($line -match '^M') {
        Write-Output $line
    }
}
"done: $($out.Count)"
