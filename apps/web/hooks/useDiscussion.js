import { useState, useEffect, useCallback, useRef } from 'react'
import { useRouter } from 'next/router'
import api from '../lib/api'
import {
  adaptDiscussion,
  adaptComment,
  buildDiscussionComments,
  appendReply,
  updateCommentInTree,
  removeCommentFromTree,
  extractCommentVotes,
  normaliseVote,
} from '../lib/olionApi'

function normalise(res) {
  return res?.data?.data ?? res?.data ?? null
}

export function useDiscussion(id) {
  const router = useRouter()
  const [discussion, setDiscussion] = useState(null)
  const [comments, setComments] = useState([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  const [voteState, setVoteState] = useState(null)
  const [voteCount, setVoteCount] = useState(0)
  const [votePending, setVotePending] = useState(false)

  const [isBookmarked, setIsBookmarked] = useState(false)
  const [bookmarkPending, setBookmarkPending] = useState(false)

  const [isEditing, setIsEditing] = useState(false)
  const [editTitle, setEditTitle] = useState('')
  const [editContent, setEditContent] = useState('')
  const [editSubmitting, setEditSubmitting] = useState(false)
  const [editError, setEditError] = useState('')

  const [deleting, setDeleting] = useState(false)

  const [newComment, setNewComment] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [submitError, setSubmitError] = useState('')

  const [replyTarget, setReplyTarget] = useState(null)
  const [replyContent, setReplyContent] = useState('')
  const [replySubmitting, setReplySubmitting] = useState(false)

  const [commentVotes, setCommentVotes] = useState({})
  const [votingCommentId, setVotingCommentId] = useState(null)

  const [toast, setToastState] = useState(null)
  const toastTimer = useRef(null)

  const showToast = useCallback((type, msg) => {
    clearTimeout(toastTimer.current)
    setToastState({ type, msg })
    toastTimer.current = setTimeout(() => setToastState(null), 3500)
  }, [])

  /* ── initial load ────────────────────────────────────────────────────── *
   * The gateway returns a discussion DTO and a *separate* comment feed, and
   * the old code expected the detail response to embed `comments` and to use
   * `_count`/`userVote`. We now adapt both responses here so the rest of the
   * hook (and every component) keeps operating on the legacy shape.        */
  useEffect(() => {
    if (!id) return
    let alive = true
    setLoading(true)
    setError('')

    ;(async () => {
      try {
        const discRes = await api.get(`/discussions/${id}`)
        if (!alive) return
        const view = adaptDiscussion(normalise(discRes))
        if (!view) {
          setError('Diskusi tidak ditemukan.')
          return
        }
        setDiscussion(view)
        setVoteCount(view._count?.votes ?? 0)
        setVoteState(view.userVote ?? null)
        setIsBookmarked(!!view.isBookmarked)

        // Comments are fetched separately; failures must not hide the post.
        try {
          const comRes = await api.get(`/discussions/${id}/comments`, {
            params: { limit: 50 },
          })
          if (!alive) return
          const tree = buildDiscussionComments(normalise(comRes), id)
          setComments(tree)
          setCommentVotes(extractCommentVotes(tree))
        } catch (_) {
          if (!alive) return
          setComments([])
          setCommentVotes({})
        }
      } catch (err) {
        if (!alive) return
        if (err.response?.status === 404) {
          setError('Diskusi tidak ditemukan.')
        } else {
          setError('Gagal memuat diskusi. Periksa koneksi kamu dan coba lagi.')
        }
      } finally {
        if (alive) setLoading(false)
      }
    })()

    return () => { alive = false }
  }, [id])

  /* ── vote diskusi (PUT /discussions/{id}/vote) ───────────────────────── */
  const handleVote = useCallback(async (value) => {
    if (votePending) return
    const previous = voteState ?? 0
    const next = previous === value ? 0 : value
    const delta = next - previous

    setVoteState(normaliseVote(next))
    setVoteCount((c) => c + delta)
    setVotePending(true)

    try {
      const res = await api.put(`/discussions/${id}/vote`, { value: next })
      const result = normalise(res)
      if (result) {
        if (Number.isFinite(result.score)) setVoteCount(result.score)
        setVoteState(normaliseVote(result.value))
      }
    } catch (err) {
      setVoteState(normaliseVote(previous))
      setVoteCount((c) => c - delta)
      if (err.response?.status === 401) {
        showToast('error', 'Kamu harus login untuk memberi vote.')
      } else {
        showToast('error', err.response?.data?.message ?? 'Gagal memberikan vote.')
      }
    } finally {
      setVotePending(false)
    }
  }, [id, voteState, votePending, showToast])

  /* ── vote komentar (PUT /comments/{id}/vote) ─────────────────────────── */
  const handleCommentVote = useCallback(async (commentId, value) => {
    if (votingCommentId) return
    const currentVote = commentVotes[commentId] ?? 0
    const next = currentVote === value ? 0 : value
    const delta = next - currentVote

    setCommentVotes((prev) => ({ ...prev, [commentId]: normaliseVote(next) }))
    setComments((prev) => updateCommentInTree(prev, commentId, (c) => ({
      ...c,
      userVote: normaliseVote(next),
      _count: { votes: (c._count?.votes ?? 0) + delta },
    })))
    setVotingCommentId(commentId)

    try {
      const res = await api.put(`/comments/${commentId}/vote`, { value: next })
      const result = normalise(res)
      if (result) {
        setComments((prev) => updateCommentInTree(prev, commentId, (c) => ({
          ...c,
          userVote: normaliseVote(result.value),
          _count: { votes: Number.isFinite(result.score) ? result.score : c._count?.votes ?? 0 },
        })))
        setCommentVotes((prev) => ({ ...prev, [commentId]: normaliseVote(result.value) }))
      }
    } catch (err) {
      setCommentVotes((prev) => ({ ...prev, [commentId]: normaliseVote(currentVote) }))
      setComments((prev) => updateCommentInTree(prev, commentId, (c) => ({
        ...c,
        userVote: normaliseVote(currentVote),
        _count: { votes: (c._count?.votes ?? 0) - delta },
      })))
      if (err.response?.status === 401) {
        showToast('error', 'Kamu harus login untuk memberi vote.')
      } else {
        showToast('error', err.response?.data?.message ?? 'Gagal vote komentar.')
      }
    } finally {
      setVotingCommentId(null)
    }
  }, [commentVotes, votingCommentId, showToast])

  /* ── kirim komentar (POST /discussions/{id}/comments) ────────────────── */
  const handleComment = useCallback(async (e) => {
    e.preventDefault()
    const text = newComment.trim()
    if (!text) return
    setSubmitting(true)
    setSubmitError('')

    const tempId = `temp-${Date.now()}`
    const optimisticComment = {
      id: tempId,
      content: text,
      createdAt: new Date().toISOString(),
      user: discussion?.user ?? null,
      _count: { votes: 0 },
      userVote: null,
      replies: [],
      _optimistic: true,
    }
    setComments((prev) => [...prev, optimisticComment])
    setNewComment('')

    try {
      const res = await api.post(`/discussions/${id}/comments`, { content: text })
      const created = adaptComment(normalise(res))
      setComments((prev) => {
        const withoutTemp = prev.filter((c) => c.id !== tempId)
        return created ? [...withoutTemp, created] : withoutTemp
      })
      if (created) {
        setCommentVotes((prev) => ({ ...prev, [created.id]: null }))
      }
      setDiscussion((prev) => prev
        ? { ...prev, _count: { ...prev._count, comments: (prev._count?.comments ?? 0) + 1 } }
        : prev)
      showToast('success', 'Komentar berhasil dikirim.')
    } catch (err) {
      setComments((prev) => prev.filter((c) => c.id !== tempId))
      const msg = err.response?.data?.message ?? 'Gagal mengirim komentar.'
      setSubmitError(msg)
      showToast('error', msg)
      setNewComment(text)
    } finally {
      setSubmitting(false)
    }
  }, [id, newComment, discussion, showToast])

  /* ── balas komentar (POST /discussions/{id}/comments + parent_id) ────── */
  const handleReply = useCallback(async (e) => {
    e.preventDefault()
    const parentId = replyTarget?.commentId
    if (!parentId || !replyContent.trim()) return
    setReplySubmitting(true)

    const text = replyContent.trim()
    const tempId = `temp-reply-${Date.now()}`
    const optimisticReply = {
      id: tempId,
      content: text,
      createdAt: new Date().toISOString(),
      user: discussion?.user ?? null,
      _count: { votes: 0 },
      userVote: null,
      replies: [],
      _optimistic: true,
    }
    setComments((prev) => appendReply(prev, parentId, optimisticReply))
    setReplyContent('')
    setReplyTarget(null)

    try {
      const res = await api.post(`/discussions/${id}/comments`, {
        content: text,
        parent_id: parentId,
      })
      const created = adaptComment(normalise(res))
      setComments((prev) => {
        const withoutTemp = removeCommentFromTree(prev, tempId)
        return created ? appendReply(withoutTemp, parentId, created) : withoutTemp
      })
      if (created) {
        setCommentVotes((prev) => ({ ...prev, [created.id]: null }))
      }
      setDiscussion((prev) => prev
        ? { ...prev, _count: { ...prev._count, comments: (prev._count?.comments ?? 0) + 1 } }
        : prev)
      showToast('success', 'Balasan terkirim.')
    } catch (err) {
      setComments((prev) => removeCommentFromTree(prev, tempId))
      showToast('error', err.response?.data?.message ?? 'Gagal mengirim balasan.')
      setReplyContent(text)
    } finally {
      setReplySubmitting(false)
    }
  }, [replyTarget, replyContent, id, discussion, showToast])

  const handleCopyLink = useCallback(() => {
    if (typeof window === 'undefined') return
    navigator.clipboard.writeText(window.location.href).then(() => {
      showToast('success', 'Link diskusi disalin.')
    }).catch(() => {
      showToast('error', 'Gagal menyalin link.')
    })
  }, [showToast])

  // ── Share (Web Share API di mobile, fallback salin link) ──────────────────
  const handleShare = useCallback(async () => {
    if (typeof window === 'undefined') return
    const shareData = {
      title: discussion?.title ?? 'Diskusi OLION',
      url: window.location.href,
    }
    if (navigator.share) {
      try {
        await navigator.share(shareData)
      } catch (err) {
        // AbortError = user membatalkan share sheet, jangan tampilkan error
        if (err?.name !== 'AbortError') handleCopyLink()
      }
    } else {
      handleCopyLink()
    }
  }, [discussion, handleCopyLink])

  // ── Bookmark toggle (optimistic) ───────────────────────────────────────────
  // The Go gateway does not expose a bookmark endpoint yet; fail gracefully
  // instead of leaving the button stuck in an active state.
  const handleToggleBookmark = useCallback(async () => {
    if (bookmarkPending || !id) return
    const next = !isBookmarked
    setIsBookmarked(next)
    setBookmarkPending(true)

    try {
      if (next) {
        await api.post(`/discussions/${id}/bookmark`)
        showToast('success', 'Diskusi disimpan ke bookmark.')
      } else {
        await api.delete(`/discussions/${id}/bookmark`)
        showToast('success', 'Bookmark dihapus.')
      }
    } catch (err) {
      setIsBookmarked(!next)
      if (err.response?.status === 404 || err.response?.status === 405) {
        showToast('error', 'Fitur bookmark belum tersedia di backend ini.')
      } else if (err.response?.status === 401) {
        showToast('error', 'Kamu harus login untuk menyimpan bookmark.')
      } else {
        showToast('error', err.response?.data?.message ?? 'Gagal memperbarui bookmark.')
      }
    } finally {
      setBookmarkPending(false)
    }
  }, [id, isBookmarked, bookmarkPending, showToast])

  // ── Edit diskusi (hanya pemilik / staff) ───────────────────────────────────
  const startEdit = useCallback(() => {
    if (!discussion) return
    setEditTitle(discussion.title)
    setEditContent(discussion.content)
    setEditError('')
    setIsEditing(true)
  }, [discussion])

  const cancelEdit = useCallback(() => {
    setIsEditing(false)
    setEditError('')
  }, [])

  const handleSaveEdit = useCallback(async (e) => {
    e?.preventDefault?.()
    if (!editTitle.trim() || !editContent.trim()) {
      setEditError('Judul dan isi diskusi tidak boleh kosong.')
      return
    }
    setEditSubmitting(true)
    setEditError('')

    try {
      const res = await api.patch(`/discussions/${id}`, {
        title: editTitle.trim(),
        content: editContent.trim(),
      })
      const updated = adaptDiscussion(normalise(res))
      setDiscussion((prev) => (updated ? { ...prev, ...updated } : prev))
      setIsEditing(false)
      showToast('success', 'Diskusi berhasil diperbarui.')
    } catch (err) {
      const msg = err.response?.data?.message ?? 'Gagal menyimpan perubahan.'
      setEditError(msg)
      showToast('error', msg)
    } finally {
      setEditSubmitting(false)
    }
  }, [id, editTitle, editContent, showToast])

  // ── Delete diskusi ──────────────────────────────────────────────────────────
  const handleDeleteDiscussion = useCallback(async () => {
    if (deleting) return
    setDeleting(true)
    try {
      await api.delete(`/discussions/${id}`)
      showToast('success', 'Diskusi berhasil dihapus.')
      setTimeout(() => router.push('/user/discussions'), 700)
    } catch (err) {
      const msg = err.response?.data?.message ?? 'Gagal menghapus diskusi.'
      showToast('error', msg)
      setDeleting(false)
    }
  }, [id, deleting, router, showToast])

  // ── Edit komentar (hanya pemilik) ──────────────────────────────────────────
  const handleUpdateComment = useCallback(async (commentId, content) => {
    if (!content.trim()) return { ok: false, message: 'Komentar tidak boleh kosong.' }
    try {
      const res = await api.patch(`/comments/${commentId}`, { content: content.trim() })
      const updated = adaptComment(normalise(res))
      setComments((prev) => updateCommentInTree(prev, commentId, (c) =>
        updated ? { ...c, content: updated.content, updatedAt: updated.updatedAt } : { ...c, content: content.trim() }
      ))
      showToast('success', 'Komentar diperbarui.')
      return { ok: true }
    } catch (err) {
      const msg = err.response?.data?.message ?? 'Gagal memperbarui komentar.'
      showToast('error', msg)
      return { ok: false, message: msg }
    }
  }, [showToast])

  // ── Delete komentar (hanya pemilik / staff) ─────────────────────────────────
  const handleDeleteComment = useCallback(async (commentId) => {
    const prevComments = comments
    setComments((prev) => removeCommentFromTree(prev, commentId))
    try {
      await api.delete(`/comments/${commentId}`)
      showToast('success', 'Komentar dihapus.')
      setDiscussion((prev) => prev
        ? { ...prev, _count: { ...prev._count, comments: Math.max(0, (prev._count?.comments ?? 1) - 1) } }
        : prev)
    } catch (err) {
      setComments(prevComments)
      showToast('error', err.response?.data?.message ?? 'Gagal menghapus komentar.')
    }
  }, [comments, showToast])

  return {
    discussion,
    comments,
    loading,
    error,
    voteState,
    voteCount,
    votePending,
    isBookmarked,
    bookmarkPending,
    handleToggleBookmark,
    isEditing,
    editTitle,
    setEditTitle,
    editContent,
    setEditContent,
    editSubmitting,
    editError,
    startEdit,
    cancelEdit,
    handleSaveEdit,
    deleting,
    handleDeleteDiscussion,
    handleUpdateComment,
    handleDeleteComment,
    newComment,
    setNewComment,
    submitting,
    submitError,
    toast,
    replyTarget,
    setReplyTarget,
    replyContent,
    setReplyContent,
    replySubmitting,
    commentVotes,
    votingCommentId,
    handleReply,
    handleCommentVote,
    handleVote,
    handleComment,
    handleCopyLink,
    handleShare,
  }
}
