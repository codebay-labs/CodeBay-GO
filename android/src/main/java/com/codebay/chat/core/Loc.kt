package com.codebay.chat.core

import java.util.Locale

object Loc {
    val zh: Boolean = Locale.getDefault().language.lowercase().startsWith("zh")

    fun t(zhText: String, enText: String): String = if (zh) zhText else enText
}
