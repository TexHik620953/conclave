// Shared Web DTO contracts. These are JSDoc types so the existing JavaScript
// frontend can be checked incrementally without a runtime/type migration.

/**
 * @typedef {Object} WorkspaceInfo
 * @property {string} id
 * @property {string} slug
 * @property {string} path
 * @property {Object} [project]
 * @property {Object} [project_binding]
 */

/**
 * @typedef {Object} SessionState
 * @property {string} id
 * @property {'build'|'conclave'} mode
 * @property {string} title
 * @property {string} [source_session_id]
 * @property {string} [model]
 * @property {string} [effort]
 * @property {boolean} [plan_only]
 * @property {boolean} [cancelled]
 * @property {boolean} [truncated]
 * @property {number} [message_count]
 * @property {string} [last_message_id]
 * @property {string} [session_version]
 * @property {number} [context_tokens]
 * @property {Object} [ledger]
 */

/**
 * @typedef {Object} WorkspacePayload
 * @property {WorkspaceInfo} workspace
 * @property {{session: SessionState, busy: boolean, model: Object, context_limit: number, profile_name?: string}} state
 * @property {string[]} [models]
 * @property {string[]} [providers]
 * @property {Object[]} [sessions]
 * @property {Object} [profile]
 * @property {string[]} [profiles]
 * @property {Object} [conclave]
 * @property {Object} [reconcile]
 * @property {Object|null} [pending_question]
 * @property {{generation: string}} [server]
 * @property {Record<string, number>} [resources]
 */

/**
 * @typedef {Object} TranscriptPage
 * @property {string} session_id
 * @property {'build'|'conclave'} mode
 * @property {Object[]} messages
 * @property {number} offset
 * @property {number} total
 * @property {boolean} has_older
 * @property {number|null} [next_before]
 * @property {string} [last_message_id]
 */

/**
 * @typedef {Object} BoardTaskSummary
 * @property {string} id
 * @property {string} title
 * @property {string} status
 * @property {number} revision
 * @property {number} priority
 * @property {number} complexity
 * @property {string} [description]
 * @property {string} [worker_id]
 * @property {string} [assignee]
 * @property {string} [branch]
 * @property {string[]} [allowed_transitions]
 * @property {Object[]} [blockers]
 */

/**
 * @typedef {Object} BoardResponse
 * @property {Object} project
 * @property {Object} [project_binding]
 * @property {BoardTaskSummary[]} tasks
 * @property {Object} queue
 * @property {Object[]} [team_runs]
 * @property {number} [revision]
 */

/**
 * @typedef {Object} ResourceRevisions
 * @property {number} state
 * @property {number} board
 * @property {number} transcript
 * @property {number} questions
 * @property {number} usage
 * @property {number} agents
 */

export const DTO_VERSION = 1
