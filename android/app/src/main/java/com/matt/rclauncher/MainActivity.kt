package com.matt.rclauncher

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ShortcutInfo
import android.content.pm.ShortcutManager
import android.graphics.drawable.Icon
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

/** The app's one screen holder: pairing until there is a server, then the launcher and files. */
class MainActivity : ComponentActivity() {
    private val asked by lazy { getSharedPreferences("rc", Context.MODE_PRIVATE) }
    private val notify = registerForActivityResult(ActivityResultContracts.RequestPermission()) { }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        val app = application as RcApp
        setContent { Screens(app) }
        lifecycleScope.launch {
            lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
                app.server.first { it != null }
                offerPin()
                askForNotifications()
            }
        }
    }

    /** The transfer progress needs it on Android 13+. A refusal only hides the notification. */
    private fun askForNotifications() {
        if (Build.VERSION.SDK_INT < 33 || asked.getBoolean("askedNotify", false)) return
        if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED) return
        asked.edit { putBoolean("askedNotify", true) }
        notify.launch(Manifest.permission.POST_NOTIFICATIONS)
    }

    /** Offers the home-screen icon, once. */
    private fun offerPin() {
        if (asked.getBoolean("pinned", false)) return
        val shortcuts = getSystemService(ShortcutManager::class.java) ?: return
        if (!shortcuts.isRequestPinShortcutSupported) return
        val info = ShortcutInfo.Builder(this, "rc")
            .setShortLabel(getString(R.string.app_name))
            .setIcon(Icon.createWithResource(this, R.mipmap.ic_launcher))
            .setIntent(Intent(this, MainActivity::class.java).setAction(Intent.ACTION_MAIN))
            .build()
        shortcuts.requestPinShortcut(info, null)
        asked.edit { putBoolean("pinned", true) }
    }
}

@Composable
private fun Screens(app: RcApp) {
    val server by app.server.collectAsStateWithLifecycle()
    val choices by app.choices.value.collectAsStateWithLifecycle()
    var files by rememberSaveable { mutableStateOf(false) }
    RcTheme(choices.theme) {
        when {
            server == null -> PairScreen(viewModel())
            files -> FilesScreen(viewModel(), app.choices, onClose = { files = false })
            else -> LauncherScreen(viewModel(), app, onFiles = { files = true })
        }
    }
}
