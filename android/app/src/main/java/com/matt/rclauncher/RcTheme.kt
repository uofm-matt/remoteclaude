package com.matt.rclauncher

import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.LocalActivity
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb

// The colors of the web pages (rc_templates.py), so that the two look like one thing. outline is
// darker than theirs, because a switch that is off is drawn in it alone.
private val DARK = darkColorScheme(
    background = Color(0xFF0B0F14), surface = Color(0xFF0B0F14), surfaceContainer = Color(0xFF161D28),
    surfaceContainerHigh = Color(0xFF1B2330), onBackground = Color(0xFFD7E0EA), onSurface = Color(0xFFD7E0EA),
    onSurfaceVariant = Color(0xFF8B98A9), outline = Color(0xFF66758A), outlineVariant = Color(0xFF243040),
    surfaceContainerHighest = Color(0xFF243040), secondaryContainer = Color(0xFF243040),
    primary = Color(0xFF4B9FFF), onPrimary = Color(0xFF0B0F14), secondary = Color(0xFFA9C4F0),
    errorContainer = Color(0xFF7F1D1D), onErrorContainer = Color.White, error = Color(0xFFF87171),
)
private val LIGHT = lightColorScheme(
    background = Color(0xFFEEF1F5), surface = Color(0xFFEEF1F5), surfaceContainer = Color.White,
    surfaceContainerHigh = Color(0xFFE6EAF0), onBackground = Color(0xFF16202E), onSurface = Color(0xFF16202E),
    onSurfaceVariant = Color(0xFF5B6B7C), outline = Color(0xFF7B8A9B), outlineVariant = Color(0xFFD7DEE7),
    surfaceContainerHighest = Color(0xFFD7DEE7), secondaryContainer = Color(0xFFD7DEE7),
    primary = Color(0xFF2563EB), onPrimary = Color.White, secondary = Color(0xFF2B4C85),
    errorContainer = Color(0xFFDC2626), onErrorContainer = Color.White, error = Color(0xFFDC2626),
)

/** What a session's dot says, in either theme. */
internal object Dots {
    val launcher = Color(0xFF22C55E)
    val waiting = Color(0xFFF59E0B)
    val desk = Color(0xFF2563EB)
    val external = Color(0xFFA78BFA)
}

@Composable
internal fun RcTheme(theme: Theme, content: @Composable () -> Unit) {
    val dark = when (theme) {
        Theme.Light -> false
        Theme.Dark -> true
        Theme.Auto -> isSystemInDarkTheme()
    }
    // the clock and the battery have to stay readable when the choice is not the phone's own
    val activity = LocalActivity.current as? ComponentActivity
    LaunchedEffect(dark) {
        val clear = Color.Transparent.toArgb()
        val bars = if (dark) SystemBarStyle.dark(clear) else SystemBarStyle.light(clear, clear)
        activity?.enableEdgeToEdge(bars, bars)
    }
    MaterialTheme(colorScheme = if (dark) DARK else LIGHT, content = content)
}
