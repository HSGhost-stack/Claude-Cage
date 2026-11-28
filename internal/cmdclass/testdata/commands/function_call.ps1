function Show-Changes {
    param([string]$Path)
    $svn = 'C:\Program Files\SVN\bin\svn.exe'
    & $svn status $Path | Where-Object { $_ -match '^[AM]' }
}
Show-Changes -Path 'src\ui'
Show-Changes 'src\modules'
