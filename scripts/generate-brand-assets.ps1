param(
    [string]$OutputRoot = ""
)

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName System.Drawing

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
if ($OutputRoot -eq "") {
    $OutputRoot = Join-Path $root "assets\branding"
}
$OutputRoot = [IO.Path]::GetFullPath($OutputRoot)
$storeRoot = Join-Path $OutputRoot "store"
New-Item -ItemType Directory -Path $OutputRoot,$storeRoot -Force | Out-Null

function New-RoundedPath {
    param([float]$X, [float]$Y, [float]$Width, [float]$Height, [float]$Radius)
    $path = [Drawing.Drawing2D.GraphicsPath]::new()
    $diameter = $Radius * 2
    $path.AddArc($X, $Y, $diameter, $diameter, 180, 90)
    $path.AddArc($X + $Width - $diameter, $Y, $diameter, $diameter, 270, 90)
    $path.AddArc($X + $Width - $diameter, $Y + $Height - $diameter, $diameter, $diameter, 0, 90)
    $path.AddArc($X, $Y + $Height - $diameter, $diameter, $diameter, 90, 90)
    $path.CloseFigure()
    return $path
}

function Draw-Mark {
    param(
        [Drawing.Graphics]$Graphics,
        [float]$Scale = 1,
        [float]$OffsetX = 0,
        [float]$OffsetY = 0
    )
    $state = $Graphics.Save()
    $Graphics.TranslateTransform($OffsetX, $OffsetY)
    $Graphics.ScaleTransform($Scale, $Scale)

    $surfacePath = New-RoundedPath 92 92 840 840 190
    $surfaceBrush = [Drawing.Drawing2D.LinearGradientBrush]::new(
        [Drawing.RectangleF]::new(92, 92, 840, 840),
        [Drawing.ColorTranslator]::FromHtml("#14273a"),
        [Drawing.ColorTranslator]::FromHtml("#091624"),
        42
    )
    $Graphics.FillPath($surfaceBrush, $surfacePath)
    $Graphics.DrawPath([Drawing.Pen]::new([Drawing.ColorTranslator]::FromHtml("#405a70"), 8), $surfacePath)

    $shadowPath = New-RoundedPath 218 254 588 470 88
    $Graphics.FillPath([Drawing.SolidBrush]::new([Drawing.Color]::FromArgb(92, 2, 11, 19)), $shadowPath)

    $drivePath = New-RoundedPath 218 238 588 470 88
    $driveBrush = [Drawing.Drawing2D.LinearGradientBrush]::new(
        [Drawing.RectangleF]::new(218, 238, 588, 470),
        [Drawing.ColorTranslator]::FromHtml("#2c455b"),
        [Drawing.ColorTranslator]::FromHtml("#1b3043"),
        90
    )
    $Graphics.FillPath($driveBrush, $drivePath)
    $Graphics.DrawPath([Drawing.Pen]::new([Drawing.ColorTranslator]::FromHtml("#b8c7d3"), 10), $drivePath)

    $separator = [Drawing.Pen]::new([Drawing.ColorTranslator]::FromHtml("#7790a3"), 10)
    $Graphics.DrawLine($separator, 223, 528, 801, 528)

    $portPath = New-RoundedPath 318 590 184 26 13
    $Graphics.FillPath([Drawing.SolidBrush]::new([Drawing.ColorTranslator]::FromHtml("#69d5e7")), $portPath)
    $Graphics.FillEllipse([Drawing.SolidBrush]::new([Drawing.Color]::FromArgb(32, 106, 199, 124)), 622, 552, 104, 104)
    $Graphics.FillEllipse([Drawing.SolidBrush]::new([Drawing.ColorTranslator]::FromHtml("#6ac77c")), 648, 578, 52, 52)

    $signalPen = [Drawing.Pen]::new([Drawing.ColorTranslator]::FromHtml("#69d5e7"), 18)
    $signalPen.StartCap = [Drawing.Drawing2D.LineCap]::Round
    $signalPen.EndCap = [Drawing.Drawing2D.LineCap]::Round
    $signalPath = [Drawing.Drawing2D.GraphicsPath]::new()
    $signalPath.AddBezier(688, 284, 742, 299, 784, 341, 799, 395)
    $Graphics.DrawPath($signalPen, $signalPath)
    $Graphics.FillEllipse([Drawing.SolidBrush]::new([Drawing.ColorTranslator]::FromHtml("#69d5e7")), 795, 397, 34, 34)

    foreach ($item in @($surfacePath,$surfaceBrush,$shadowPath,$drivePath,$driveBrush,$separator,$portPath,$signalPen,$signalPath)) {
        $item.Dispose()
    }
    $Graphics.Restore($state)
}

function New-MarkPngBytes {
    param([int]$Size)
    $bitmap = [Drawing.Bitmap]::new($Size, $Size, [Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $graphics = [Drawing.Graphics]::FromImage($bitmap)
    $graphics.SmoothingMode = [Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $graphics.InterpolationMode = [Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
    $graphics.PixelOffsetMode = [Drawing.Drawing2D.PixelOffsetMode]::HighQuality
    $graphics.Clear([Drawing.Color]::Transparent)
    Draw-Mark $graphics ($Size / 1024)
    $stream = [IO.MemoryStream]::new()
    $bitmap.Save($stream, [Drawing.Imaging.ImageFormat]::Png)
    $bytes = $stream.ToArray()
    $stream.Dispose()
    $graphics.Dispose()
    $bitmap.Dispose()
    return $bytes
}

function Write-MultiFrameIcon {
    param([string]$Path, [int[]]$Sizes)
    $frames = @()
    foreach ($size in $Sizes) {
        $frames += ,@{ Size = $size; Bytes = [byte[]](New-MarkPngBytes $size) }
    }
    $stream = [IO.File]::Open($Path, [IO.FileMode]::Create, [IO.FileAccess]::Write)
    $writer = [IO.BinaryWriter]::new($stream)
    try {
        $writer.Write([uint16]0)
        $writer.Write([uint16]1)
        $writer.Write([uint16]$frames.Count)
        $offset = 6 + (16 * $frames.Count)
        foreach ($frame in $frames) {
            $dimension = if ($frame.Size -ge 256) { 0 } else { $frame.Size }
            $writer.Write([byte]$dimension)
            $writer.Write([byte]$dimension)
            $writer.Write([byte]0)
            $writer.Write([byte]0)
            $writer.Write([uint16]1)
            $writer.Write([uint16]32)
            $writer.Write([uint32]$frame.Bytes.Length)
            $writer.Write([uint32]$offset)
            $offset += $frame.Bytes.Length
        }
        foreach ($frame in $frames) {
            $writer.Write([byte[]]$frame.Bytes)
        }
    }
    finally {
        $writer.Dispose()
        $stream.Dispose()
    }
}

foreach ($spec in @(
    @{ Path = (Join-Path $OutputRoot "DeveloperMount-1024.png"); Size = 1024 },
    @{ Path = (Join-Path $storeRoot "app-icon-512.png"); Size = 512 },
    @{ Path = (Join-Path $storeRoot "app-tile-300.png"); Size = 300 },
    @{ Path = (Join-Path $OutputRoot "DeveloperMount-256.png"); Size = 256 }
)) {
    [IO.File]::WriteAllBytes($spec.Path, (New-MarkPngBytes $spec.Size))
}

Write-MultiFrameIcon (Join-Path $OutputRoot "DeveloperMount.ico") @(16,20,24,32,40,48,64,128,256)

$hero = [Drawing.Bitmap]::new(1920, 1080, [Drawing.Imaging.PixelFormat]::Format24bppRgb)
$heroGraphics = [Drawing.Graphics]::FromImage($hero)
$heroGraphics.SmoothingMode = [Drawing.Drawing2D.SmoothingMode]::AntiAlias
$heroBackground = [Drawing.Drawing2D.LinearGradientBrush]::new(
    [Drawing.Rectangle]::new(0, 0, 1920, 1080),
    [Drawing.ColorTranslator]::FromHtml("#07131f"),
    [Drawing.ColorTranslator]::FromHtml("#13293d"),
    20
)
$heroGraphics.FillRectangle($heroBackground, 0, 0, 1920, 1080)

$gridPen = [Drawing.Pen]::new([Drawing.Color]::FromArgb(15, 108, 181, 204), 1)
for ($x = 0; $x -le 1920; $x += 96) { $heroGraphics.DrawLine($gridPen, $x, 0, $x, 1080) }
for ($y = 0; $y -le 1080; $y += 96) { $heroGraphics.DrawLine($gridPen, 0, $y, 1920, $y) }

$linkPen = [Drawing.Pen]::new([Drawing.Color]::FromArgb(115, 105, 213, 231), 6)
$linkPen.StartCap = [Drawing.Drawing2D.LineCap]::Round
$linkPen.EndCap = [Drawing.Drawing2D.LineCap]::Round
$heroGraphics.DrawBezier($linkPen, 260, 760, 520, 540, 640, 490, 830, 520)
$heroGraphics.DrawBezier($linkPen, 1090, 520, 1320, 450, 1430, 250, 1680, 330)
foreach ($node in @(@(240,740),@(810,500),@(1070,500),@(1660,310))) {
    $heroGraphics.FillEllipse([Drawing.SolidBrush]::new([Drawing.ColorTranslator]::FromHtml("#69d5e7")), $node[0], $node[1], 40, 40)
}
Draw-Mark $heroGraphics 0.62 640 220

$hero.Save((Join-Path $storeRoot "hero-1920x1080.png"), [Drawing.Imaging.ImageFormat]::Png)
foreach ($item in @($heroBackground,$gridPen,$linkPen,$heroGraphics,$hero)) { $item.Dispose() }

$poster = [Drawing.Bitmap]::new(1440, 2160, [Drawing.Imaging.PixelFormat]::Format24bppRgb)
$posterGraphics = [Drawing.Graphics]::FromImage($poster)
$posterGraphics.SmoothingMode = [Drawing.Drawing2D.SmoothingMode]::AntiAlias
$posterGraphics.TextRenderingHint = [Drawing.Text.TextRenderingHint]::ClearTypeGridFit
$posterBackground = [Drawing.Drawing2D.LinearGradientBrush]::new(
    [Drawing.Rectangle]::new(0, 0, 1440, 2160),
    [Drawing.ColorTranslator]::FromHtml("#07131f"),
    [Drawing.ColorTranslator]::FromHtml("#17324a"),
    25
)
$posterGraphics.FillRectangle($posterBackground, 0, 0, 1440, 2160)

$posterGridPen = [Drawing.Pen]::new([Drawing.Color]::FromArgb(18, 108, 181, 204), 1)
for ($x = 0; $x -le 1440; $x += 96) { $posterGraphics.DrawLine($posterGridPen, $x, 0, $x, 2160) }
for ($y = 0; $y -le 2160; $y += 96) { $posterGraphics.DrawLine($posterGridPen, 0, $y, 1440, $y) }

$posterLinkPen = [Drawing.Pen]::new([Drawing.Color]::FromArgb(105, 105, 213, 231), 7)
$posterLinkPen.StartCap = [Drawing.Drawing2D.LineCap]::Round
$posterLinkPen.EndCap = [Drawing.Drawing2D.LineCap]::Round
$posterGraphics.DrawBezier($posterLinkPen, 90, 1550, 340, 1330, 470, 1450, 670, 1290)
$posterGraphics.DrawBezier($posterLinkPen, 770, 1290, 980, 1140, 1120, 1040, 1370, 1140)
foreach ($node in @(@(70,1530),@(650,1270),@(750,1270),@(1350,1120))) {
    $nodeBrush = [Drawing.SolidBrush]::new([Drawing.ColorTranslator]::FromHtml("#69d5e7"))
    $posterGraphics.FillEllipse($nodeBrush, $node[0], $node[1], 40, 40)
    $nodeBrush.Dispose()
}

Draw-Mark $posterGraphics 0.88 269 238

$titleFont = [Drawing.Font]::new("Segoe UI", 88, [Drawing.FontStyle]::Bold, [Drawing.GraphicsUnit]::Pixel)
$taglineFont = [Drawing.Font]::new("Segoe UI", 33, [Drawing.FontStyle]::Regular, [Drawing.GraphicsUnit]::Pixel)
$titleBrush = [Drawing.SolidBrush]::new([Drawing.ColorTranslator]::FromHtml("#eef7fb"))
$taglineBrush = [Drawing.SolidBrush]::new([Drawing.ColorTranslator]::FromHtml("#a9c4d4"))
$centered = [Drawing.StringFormat]::new()
$centered.Alignment = [Drawing.StringAlignment]::Center
$centered.LineAlignment = [Drawing.StringAlignment]::Center
$posterGraphics.DrawString(
    "Developer Mount",
    $titleFont,
    $titleBrush,
    [Drawing.RectangleF]::new(80, 1240, 1280, 150),
    $centered
)
$posterGraphics.DrawString(
    "Remote workspaces. Native Windows drive letters.",
    $taglineFont,
    $taglineBrush,
    [Drawing.RectangleF]::new(120, 1390, 1200, 120),
    $centered
)

$poster.Save((Join-Path $storeRoot "poster-1440x2160.png"), [Drawing.Imaging.ImageFormat]::Png)
foreach ($item in @(
    $posterBackground,
    $posterGridPen,
    $posterLinkPen,
    $titleFont,
    $taglineFont,
    $titleBrush,
    $taglineBrush,
    $centered,
    $posterGraphics,
    $poster
)) {
    $item.Dispose()
}

Write-Host "Generated Developer Mount branding assets in $OutputRoot"
