/**
 * Adapter between the OLION Go API (snake_case DTOs) and the legacy
 * view-model shapes the React components were written against.
 *
 * The gateway contract (contracts/openapi/public.v1.yaml) differs from the
 * old Prisma/Node API the UI was built for:
 *
 *   Go DTO                              legacy view-model
 *   ----------------------------------  ---------------------------------------
 *   author.handle                       user.profile.username
 *   score / comment_count               _count.votes / _count.comments
 *   my_vote                             userVote
 *   category {id, slug, name}           category {id, slug, name} (same)
 *   created_at / updated_at             createdAt / updatedAt
 *   parent_id                           (flat) -> nested comment.replies
 *
 * Keeping every mapping in this one module means components keep working
 * unchanged while the app talks to the real gateway. If the backend gains a
 * friendlier field later, only this file has to change.
 */

export const ANONYMOUS_HANDLE = 'Anonim'

/** Normalise the Go vote representation (0 = no vote) to the legacy one. */
export function normaliseVote(value) {
  return value === 1 || value === -1 ? value : null
}

/**
 * Flatten a paginated/unwrapped axios payload into an array. The response
 * interceptor already unwraps `{data, meta}` envelopes, but callers sometimes
 * pass the raw envelope, so accept both shapes.
 */
export function asList(payload) {
  if (Array.isArray(payload)) return payload
  if (payload && Array.isArray(payload.data)) return payload.data
  return []
}

function adaptAuthor(dto) {
  const author = dto?.author || {}
  return {
    // The Go API exposes a pseudonym, not the auth user id. Keeping it on the
    // legacy `id`/`userId` fields lets the existing components behave sanely.
    id: author.pseudonym_id ?? null,
    isVerifiedExpert: false,
    profile: {
      username: author.handle ?? ANONYMOUS_HANDLE,
      avatarUrl: null,
      avatarBorder: null,
      reputation: null,
    },
  }
}

/** Map a Go discussionDTO onto the legacy Discussion shape. */
export function adaptDiscussion(dto) {
  if (!dto || typeof dto !== 'object') return null
  return {
    id: dto.id,
    title: dto.title ?? '',
    content: dto.content ?? '',
    mode: dto.mode ?? null,
    discipline: dto.discipline ?? null,
    createdAt: dto.created_at ?? null,
    updatedAt: dto.updated_at ?? null,
    categoryId: dto.category?.id ?? null,
    category: dto.category
      ? { id: dto.category.id, slug: dto.category.slug, name: dto.category.name }
      : null,
    userId: dto.author?.pseudonym_id ?? null,
    user: adaptAuthor(dto),
    _count: {
      votes: Number.isFinite(dto.score) ? dto.score : 0,
      comments: Number.isFinite(dto.comment_count) ? dto.comment_count : 0,
    },
    userVote: normaliseVote(dto.my_vote),
    isBookmarked: false,
    isHidden: !!dto.is_hidden,
    // The Go contract does not expose a view counter yet.
    viewCount: null,
  }
}

/** Map a Go commentDTO onto the legacy Comment shape. */
export function adaptComment(dto) {
  if (!dto || typeof dto !== 'object') return null
  return {
    id: dto.id,
    discussionId: dto.discussion_id ?? null,
    parentId: dto.parent_id ?? null,
    depth: dto.depth ?? 0,
    content: dto.content ?? '',
    createdAt: dto.created_at ?? null,
    updatedAt: dto.updated_at ?? null,
    user: adaptAuthor(dto),
    userId: dto.author?.pseudonym_id ?? null,
    _count: { votes: Number.isFinite(dto.score) ? dto.score : 0 },
    userVote: normaliseVote(dto.my_vote),
    isHidden: !!dto.is_hidden,
    replies: [],
  }
}

/** Map a list of discussionDTOs. */
export function adaptDiscussionList(list) {
  return asList(list).map(adaptDiscussion).filter(Boolean)
}

/**
 * Build the nested comment tree the UI expects from a flat list of
 * commentDTOs. Orphans (missing parent in the page window) are promoted to
 * roots so they are never dropped.
 */
export function buildCommentTree(list) {
  const views = asList(list).map(adaptComment).filter(Boolean)
  const byId = new Map(views.map((comment) => [comment.id, comment]))
  const roots = []
  for (const comment of views) {
    const parent = comment.parentId ? byId.get(comment.parentId) : null
    if (parent) parent.replies.push(comment)
    else roots.push(comment)
  }
  return roots
}

/**
 * Filter a flat list of commentDTOs down to one discussion and build its tree.
 *
 * NOTE: the Go endpoint `GET /discussions/{id}/comments` currently ignores the
 * path id and returns the global (visible) comment feed, newest first, capped
 * by `limit` (max 50). We therefore filter by `discussion_id` client-side.
 * Older discussions whose comments fall outside the first page will render
 * empty until the backend adds a `discussion_id` filter — tracked separately.
 */
export function buildDiscussionComments(list, discussionId) {
  const own = asList(list).filter(
    (comment) => comment && comment.discussion_id === discussionId
  )
  return buildCommentTree(own)
}

/** Depth-first map over a comment tree, returning a new tree. */
export function updateCommentInTree(list, commentId, updater) {
  return list.map((comment) => {
    if (comment.id === commentId) return updater(comment)
    if (comment.replies?.length) {
      return { ...comment, replies: updateCommentInTree(comment.replies, commentId, updater) }
    }
    return comment
  })
}

/** Append a reply under its parent, returning a new tree. */
export function appendReply(list, parentId, reply) {
  return list.map((comment) => {
    if (comment.id === parentId) {
      return { ...comment, replies: [...(comment.replies || []), reply] }
    }
    if (comment.replies?.length) {
      return { ...comment, replies: appendReply(comment.replies, parentId, reply) }
    }
    return comment
  })
}

/** Remove a comment (and its subtree) from a tree. */
export function removeCommentFromTree(list, commentId) {
  return list
    .filter((comment) => comment.id !== commentId)
    .map((comment) =>
      comment.replies?.length
        ? { ...comment, replies: removeCommentFromTree(comment.replies, commentId) }
        : comment
    )
}

/** Build the legacy `{ commentId: userVote }` map from a comment tree. */
export function extractCommentVotes(list = []) {
  const map = {}
  const walk = (comments) => {
    for (const comment of comments) {
      if (comment.userVote != null) map[comment.id] = comment.userVote
      if (comment.replies?.length) walk(comment.replies)
    }
  }
  walk(list)
  return map
}
