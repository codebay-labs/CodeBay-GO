package com.codebay.chat

import com.codebay.chat.ui.visibleKnowledgeContent
import org.junit.Assert.assertEquals
import org.junit.Test

class KnowledgeDisplayTest {
    @Test fun hidesOnlyParenthesizedArtifactMachineRefs() {
        val content = "E17 · demo.html v3 (kn-auto-artifact-123abc)\nE18 · v2 (保留原说明) (kn-auto-artifact-abcdef)"
        assertEquals("E17 · demo.html v3\nE18 · v2 (保留原说明)", visibleKnowledgeContent(content))
        assertEquals("kn-auto-artifact-123abc (other-id)", visibleKnowledgeContent("kn-auto-artifact-123abc (other-id)"))
        assertEquals("E17 · demo.html v3 (kn-auto-artifact-123abc)\nE18 · v2 (保留原说明) (kn-auto-artifact-abcdef)", content)
    }
}
