package com.codebay.chat

import android.graphics.Bitmap
import androidx.compose.material3.Text
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.codebay.chat.ui.BrandSplash
import com.codebay.chat.ui.BRAND_SPLASH_MIN_MILLIS
import com.codebay.chat.ui.BrandStartup
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.util.concurrent.atomic.AtomicInteger

@RunWith(AndroidJUnit4::class)
class BrandSplashUiCheck {
    @get:Rule val rule = createComposeRule()

    @Test fun approvedArtworkAndLoadingAreVisible() {
        rule.setContent { BrandSplash() }
        rule.onNodeWithTag("brand-splash").assertIsDisplayed()
        rule.onNodeWithContentDescription("CodeBay. You’re the captain. AI is your crew.").assertIsDisplayed()
        rule.onNodeWithTag("brand-splash-loading").assertIsDisplayed()

        val screenshot = rule.onNodeWithTag("brand-splash").captureToImage().asAndroidBitmap()
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        File(context.cacheDir, "brand-splash-verification.png").outputStream().use {
            screenshot.compress(Bitmap.CompressFormat.PNG, 100, it)
        }
    }

    @Test fun startupInitializesImmediatelyThenTransitionsAfterMinimumHold() {
        val initializations = AtomicInteger()
        rule.mainClock.autoAdvance = false
        rule.setContent {
            BrandStartup(initialize = { initializations.incrementAndGet() }) {
                Text("Ready $it")
            }
        }
        rule.onNodeWithTag("brand-splash").assertIsDisplayed()
        assertEquals(0, initializations.get())
        rule.mainClock.advanceTimeBy(96)
        assertEquals(1, initializations.get())
        rule.onNodeWithTag("brand-splash").assertIsDisplayed()
        rule.onNodeWithText("Ready 1").assertDoesNotExist()
        rule.mainClock.advanceTimeBy(BRAND_SPLASH_MIN_MILLIS - 200)
        rule.onNodeWithTag("brand-splash").assertIsDisplayed()
        rule.mainClock.advanceTimeBy(250)
        rule.onNodeWithText("Ready 1").assertIsDisplayed()
        rule.onNodeWithTag("brand-splash").assertDoesNotExist()
        rule.mainClock.advanceTimeBy(1000)
        assertEquals(1, initializations.get())
    }
}
