package com.codebay.chat.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.Base64
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.painter.BitmapPainter
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.FilePreviewDto
import com.codebay.chat.core.FilePreviewUi
import com.codebay.chat.core.LinkTarget
import com.codebay.chat.core.Loc
import java.util.Locale

@Composable
fun FilePreviewScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val context = LocalContext.current
    val preview = state.preview
    val dto = preview.dto
    val displayName = dto?.name?.takeIf { it.isNotEmpty() }
        ?: preview.path.substringAfterLast('/').substringAfterLast('\\').ifEmpty { preview.path }
    val pathLabel = dto?.path?.takeIf { it.isNotEmpty() } ?: preview.path
    val remote = dto?.remote.orEmpty()
    val remoteLabel = if (dto?.immutable == true) {
        Loc.t("成果快照", "Deliverable snapshot")
    } else if (remote.isNotEmpty()) {
        "${Loc.t("远端", "Remote")} · $remote"
    } else {
        Loc.t("本机", "Local")
    }
    val isMarkdown = (dto?.kind ?: "text") == "text" &&
        (dto?.name.orEmpty().lowercase(Locale.ROOT).let { it.endsWith(".md") || it.endsWith(".markdown") } ||
            preview.path.lowercase(Locale.ROOT).let { it.endsWith(".md") || it.endsWith(".markdown") })
    var renderMarkdown by remember(preview.path) { mutableStateOf(true) }
    var wrap by remember(preview.path) { mutableStateOf(true) }
    val showCode = (dto?.kind ?: "text") == "text" && (!isMarkdown || !renderMarkdown)

    Column(Modifier.fillMaxSize().background(palette.bg).testTag("screen-file-preview")) {
        Row(
            modifier = Modifier.fillMaxWidth().height(56.dp).background(palette.bg).padding(horizontal = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            GlassAction(
                "chevron-left",
                modifier = Modifier.testTag("preview-back"),
                onClick = vm::goBack,
            )
            Column(
                modifier = Modifier.weight(1f),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.Center,
            ) {
                AppText(
                    displayName,
                    color = palette.text,
                    size = 16.sp,
                    weight = FontWeight.SemiBold,
                    maxLines = 1,
                    modifier = Modifier.testTag("preview-title"),
                )
                AppText(
                    "$pathLabel · $remoteLabel",
                    color = palette.text3,
                    size = 11.sp,
                    maxLines = 1,
                    modifier = Modifier.testTag("preview-subtitle"),
                )
            }
            Spacer(Modifier.width(44.dp))
        }
        if (dto != null && preview.error.isEmpty()) {
            Row(
                modifier = Modifier.fillMaxWidth().background(palette.bg).padding(horizontal = 12.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PreviewChip(
                    label = Loc.t("复制路径", "Copy path"),
                    tag = "preview-copy-path",
                    onClick = {
                        val manager = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                        manager?.setPrimaryClip(ClipData.newPlainText("path", dto.path))
                        vm.notify(Loc.t("已复制路径", "Path copied"))
                    },
                )
                if (showCode) {
                    PreviewChip(
                        label = if (wrap) Loc.t("不换行", "No wrap") else Loc.t("自动换行", "Wrap"),
                        tag = "preview-wrap",
                        onClick = { wrap = !wrap },
                    )
                }
                if (isMarkdown) {
                    PreviewChip(
                        label = if (renderMarkdown) Loc.t("源码", "Source") else Loc.t("渲染", "Render"),
                        tag = "preview-mode",
                        onClick = { renderMarkdown = !renderMarkdown },
                    )
                }
            }
            HLine()
        }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when {
                preview.error.isNotEmpty() -> PreviewError(preview, vm)
                preview.loading && dto == null -> PreviewLoading()
                dto == null -> PreviewLoading()
                dto.kind == "image" -> PreviewImage(dto)
                dto.kind == "binary" -> PreviewBinary(dto)
                isMarkdown && renderMarkdown -> PreviewMarkdown(preview, vm, context)
                else -> PreviewCode(preview, wrap, vm)
            }
        }
    }
}

@Composable
private fun PreviewChip(label: String, tag: String, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .testTag(tag)
            .clip(RoundedCornerShape(50))
            .background(palette.surface2)
            .tap(onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 6.dp),
    ) {
        AppText(label, color = palette.text2, size = 12.sp, maxLines = 1)
    }
}

@Composable
private fun PreviewLoading() {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier.fillMaxSize().testTag("preview-loading"),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        CircularProgressIndicator(Modifier.size(22.dp), color = palette.primary, strokeWidth = 2.dp)
        AppText(
            Loc.t("正在加载文件…", "Loading file…"),
            color = palette.text3,
            size = 12.5.sp,
            modifier = Modifier.padding(top = 10.dp),
        )
    }
}

@Composable
private fun PreviewError(preview: FilePreviewUi, vm: ChatViewModel) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier.fillMaxSize().padding(24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        AppText(
            preview.error,
            color = palette.text2,
            size = 14.sp,
            modifier = Modifier.testTag("preview-error"),
        )
        Box(
            modifier = Modifier
                .padding(top = 14.dp)
                .testTag("preview-retry")
                .clip(RoundedCornerShape(50))
                .background(palette.primarySoft)
                .tap { vm.retryFilePreview() }
                .padding(horizontal = 18.dp, vertical = 8.dp),
        ) {
            AppText(Loc.t("重试", "Retry"), color = palette.primary, size = 13.5.sp, weight = FontWeight.Medium)
        }
    }
}

@Composable
private fun PreviewImage(dto: FilePreviewDto) {
    val palette = LocalPalette.current
    val bitmap = remember(dto.data) {
        runCatching {
            val bytes = Base64.decode(dto.data, Base64.DEFAULT)
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size)
        }.getOrNull()
    }
    var scale by remember(dto.data) { mutableStateOf(1f) }
    var offsetX by remember(dto.data) { mutableStateOf(0f) }
    var offsetY by remember(dto.data) { mutableStateOf(0f) }
    if (bitmap == null) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            AppText(
                Loc.t("图片无法解码", "Could not decode image"),
                color = palette.text2,
                size = 13.5.sp,
                modifier = Modifier.testTag("preview-image-error"),
            )
        }
        return
    }
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(palette.bg)
            .testTag("preview-image")
            .pointerInput(dto.data) {
                detectTransformGestures { _, pan, zoom, _ ->
                    val next = (scale * zoom).coerceIn(1f, 5f)
                    if (next <= 1.01f) {
                        offsetX = 0f
                        offsetY = 0f
                    } else {
                        offsetX += pan.x
                        offsetY += pan.y
                    }
                    scale = next
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        Image(
            painter = remember(bitmap) { BitmapPainter(bitmap.asImageBitmap()) },
            contentDescription = dto.name.ifEmpty { Loc.t("图片预览", "Image preview") },
            contentScale = ContentScale.Fit,
            modifier = Modifier
                .fillMaxSize()
                .graphicsLayer(
                    scaleX = scale,
                    scaleY = scale,
                    translationX = offsetX,
                    translationY = offsetY,
                ),
        )
        val sizeLabel = buildString {
            if (dto.width > 0 && dto.height > 0) append("${dto.width}×${dto.height} · ")
            append(formatBytes(dto.bytes))
        }
        Box(
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .padding(bottom = 14.dp)
                .clip(RoundedCornerShape(50))
                .background(palette.surface2)
                .padding(horizontal = 12.dp, vertical = 5.dp),
        ) {
            AppText(
                "$sizeLabel · ${Loc.t("双指缩放", "Pinch to zoom")}",
                color = palette.text2,
                size = 11.sp,
                maxLines = 1,
            )
        }
    }
}

@Composable
private fun PreviewBinary(dto: FilePreviewDto) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(20.dp).testTag("preview-binary"),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        AppText(
            Loc.t("二进制文件，暂不支持预览", "Binary file preview is unavailable"),
            color = palette.text,
            size = 14.sp,
            weight = FontWeight.Medium,
        )
        PreviewMetaRow(Loc.t("文件名", "Name"), dto.name)
        PreviewMetaRow(Loc.t("路径", "Path"), dto.path)
        PreviewMetaRow(Loc.t("类型", "Type"), dto.mimeType.ifEmpty { "application/octet-stream" })
        PreviewMetaRow(Loc.t("大小", "Size"), formatBytes(dto.bytes))
    }
}

@Composable
private fun PreviewMetaRow(label: String, value: String) {
    val palette = LocalPalette.current
    Column(Modifier.fillMaxWidth()) {
        AppText(label, color = palette.text3, size = 11.sp)
        AppText(value, color = palette.text, size = 13.sp, modifier = Modifier.padding(top = 1.dp))
    }
}

@Composable
private fun PreviewMarkdown(preview: FilePreviewUi, vm: ChatViewModel, context: Context) {
    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 14.dp, vertical = 10.dp)
            .testTag("preview-markdown"),
    ) {
        MarkdownView(
            text = preview.content,
            ownBubble = false,
            modifier = Modifier.fillMaxWidth(),
            mentionMembers = emptyList(),
            onTargetClick = { target -> handlePreviewTarget(target, vm, context) },
        )
        if (preview.hasMore || preview.loadingMore) {
            PreviewLoadMore(preview, vm)
        }
    }
}

@Composable
private fun PreviewCode(preview: FilePreviewUi, wrap: Boolean, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val content = preview.content
    val lines = remember(content) { if (content.isEmpty()) listOf("") else content.split('\n') }
    val firstLine = preview.startLine.coerceAtLeast(1)
    val anchor = preview.line
    val dto = preview.dto
    val highlightStart = if (anchor > 0) (dto?.targetLine?.takeIf { it > 0 } ?: anchor) else 0
    val highlightEnd = if (anchor > 0) maxOf(highlightStart, dto?.targetEndLine?.takeIf { it > 0 } ?: highlightStart) else 0
    val listState = rememberLazyListState()
    val horizontalState = rememberScrollState()
    LaunchedEffect(preview.path, preview.line, firstLine) {
        if (highlightStart > 0) {
            val index = highlightStart - firstLine
            if (index in lines.indices) listState.scrollToItem(index)
        }
    }
    LazyColumn(
        state = listState,
        modifier = Modifier.fillMaxSize().testTag("preview-code"),
    ) {
        if (content.isEmpty()) {
            item(key = "preview-empty") {
                AppText(
                    Loc.t("文件为空", "Empty file"),
                    color = palette.text3,
                    size = 13.sp,
                    modifier = Modifier.padding(16.dp),
                )
            }
        }
        itemsIndexed(lines, key = { index, _ -> "$firstLine-$index" }) { index, text ->
            val lineNo = firstLine + index
            val hot = highlightStart > 0 && lineNo in highlightStart..highlightEnd
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(if (hot) palette.primarySoft else Color.Transparent)
                    .testTag("preview-line-$lineNo")
                    .heightIn(min = 20.dp),
            ) {
                Box(
                    modifier = Modifier.width(44.dp).padding(end = 8.dp, top = 2.dp, bottom = 2.dp),
                    contentAlignment = Alignment.TopEnd,
                ) {
                    AppText(
                        lineNo.toString(),
                        color = if (hot) palette.primary else palette.text3,
                        size = 11.sp,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 1,
                    )
                }
                val styled = remember(text, palette.dark) { highlightLine(text, palette) }
                val style = TextStyle(
                    color = palette.text,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 12.5.sp,
                    lineHeight = 18.sp,
                )
                if (wrap) {
                    Text(
                        styled,
                        style = style,
                        softWrap = true,
                        modifier = Modifier.weight(1f).padding(end = 12.dp, top = 2.dp, bottom = 2.dp),
                    )
                } else {
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .horizontalScroll(horizontalState)
                            .padding(end = 12.dp, top = 2.dp, bottom = 2.dp),
                    ) {
                        Text(styled, style = style, softWrap = false, maxLines = 1)
                    }
                }
            }
        }
        if (preview.hasMore || preview.loadingMore) {
            item(key = "preview-more") {
                PreviewLoadMore(preview, vm)
            }
        }
    }
}

@Composable
private fun PreviewLoadMore(preview: FilePreviewUi, vm: ChatViewModel) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("preview-load-more")
            .tap(enabled = !preview.loadingMore) { vm.loadMoreFilePreview() }
            .padding(vertical = 16.dp),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (preview.loadingMore) {
            CircularProgressIndicator(Modifier.size(15.dp), color = palette.primary, strokeWidth = 2.dp)
            Spacer(Modifier.width(8.dp))
            AppText(Loc.t("加载中…", "Loading…"), color = palette.text2, size = 13.sp)
        } else {
            AppText(
                Loc.t("加载更多行", "Load more lines"),
                color = palette.primary,
                size = 13.sp,
                weight = FontWeight.Medium,
            )
        }
    }
}

private fun handlePreviewTarget(target: LinkTarget, vm: ChatViewModel, context: Context) {
    when (target) {
        is LinkTarget.File -> vm.openPreviewRelative(target.path, target.line, target.endLine)
        is LinkTarget.Url -> if (!openExternalUrl(context, target.url)) {
            vm.notify(Loc.t("无法打开该链接", "Could not open link"))
        }
        is LinkTarget.Mention -> vm.notify(Loc.t("预览中不支持 @ 成员", "Mentions are not available in preview"))
        is LinkTarget.MessageRef -> vm.notify(Loc.t("预览中不支持消息跳转", "Message links are not available in preview"))
    }
}

private fun formatBytes(bytes: Long): String {
    if (bytes < 1024L) return "$bytes B"
    val kb = bytes / 1024.0
    if (kb < 1024.0) return String.format(Locale.ROOT, "%.1f KB", kb)
    val mb = kb / 1024.0
    return String.format(Locale.ROOT, "%.2f MB", mb)
}

private val codeTokenPattern = Regex(
    """(//.*$|#.*$|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`[^`]*`|\b\d+(?:\.\d+)?\b|\b(?:fun|val|var|class|object|interface|package|import|func|type|struct|const|let|def|from|return|if|else|for|while|try|catch|throw|switch|case|break|continue|true|false|null|nil|None|True|False|public|private|new|go|defer|select|range|map|chan)\b)""",
)

private fun highlightLine(text: String, palette: Palette): AnnotatedString {
    if (text.isEmpty()) return AnnotatedString("")
    if (text.length > 4096) return AnnotatedString(text)
    return buildAnnotatedString {
        var cursor = 0
        for (match in codeTokenPattern.findAll(text)) {
            if (match.range.first > cursor) {
                append(text.substring(cursor, match.range.first))
            }
            val token = match.value
            val color = when {
                token.startsWith("//") || token.startsWith("#") -> palette.text3
                token.startsWith("\"") || token.startsWith("'") || token.startsWith("`") -> palette.green
                token[0].isDigit() -> palette.warning
                else -> palette.primary
            }
            withStyle(SpanStyle(color = color)) { append(token) }
            cursor = match.range.last + 1
        }
        if (cursor < text.length) append(text.substring(cursor))
    }
}
