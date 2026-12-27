// Templates create ordinary, editable profiles. Model assignments come from
// the selected profile; choosing a process never installs a provider or key.
export const workflows = [
  {
    name: 'Analysis', roles: ['researcher', 'analyst'],
    instructions: 'Inspect the existing system. Have the analyst synthesize findings, requirements, risks and open questions from the research. Report evidence without editing files.',
  },
  {
    name: 'Development', roles: ['coder', 'senior', 'researcher'],
    instructions: 'Implement the requested change in small, ordered tasks. Assign complex work to senior and include regression checks with each change.',
  },
  {
    name: 'Testing', roles: ['researcher', 'tester', 'verifier'],
    instructions: 'Identify risks, design test cases and run available checks. Finish with an independent verification report covering failures and missing evidence. Do not edit files.',
  },
  {
    name: 'Full cycle', roles: ['analyst', 'researcher', 'coder', 'senior', 'tester', 'verifier'],
    instructions: 'Clarify acceptance criteria, implement the change with tests, then check edge cases. Make final verification depend on the implementation and test tasks. Report results against each requirement.',
  },
  {
    name: 'Code review', roles: ['researcher', 'reviewer'],
    instructions: 'Inspect the changes and their callers. Finish with a read-only review of regression risks and test gaps. Rank findings by impact and cite files and lines.',
  },
]

const read = ['read_file', 'list_dir', 'glob', 'grep', 'git']
export const toolSets = {
  inspect: read,
  verify: [...read, 'run_check'],
  edit: [...read, 'write_file', 'edit_file'],
  develop: [...read, 'write_file', 'edit_file', 'shell'],
}
export const roles = {
  coder: ['develop', 'Implement scoped changes, add regression tests and check the result.'],
  senior: ['develop', 'Handle complex changes, integration boundaries and compatibility risks.'],
  analyst: ['inspect', 'Trace requirements to existing behavior and define measurable acceptance criteria.'],
  researcher: ['inspect', 'Gather evidence from the repository and explain dependencies and risks.'],
  tester: ['verify', 'Exercise normal, boundary and failure cases with fixtures and available checks.'],
  verifier: ['verify', 'Independently verify every acceptance criterion and report PASS or FAIL with evidence.'],
  reviewer: ['inspect', 'Review the diff, identify defects and cite locations and reproduction steps.'],
  integrator: ['develop', 'Reconcile interfaces and validate the combined changes.'],
  docs: ['edit', 'Update user-facing instructions and examples for the changed behavior.'],
}

export function roleDefaults(id) {
  const [tools, responsibility] = roles[id] || ['inspect', '']
  return { id, responsibility, tools: [...toolSets[tools]] }
}

export function workflowProfile(base, template) {
  if (!template) return base
  const workers = template.roles.map(id => {
    const role = roleDefaults(id)
    const routing = base.workers.find(w => w.id === id) ||
      base.workers.find(w => w.id === ({ analyst: 'researcher', tester: 'verifier', reviewer: 'researcher' })[id]) || base.agent
    const { model, effort, retry_model, retry_effort, max_steps } = routing
    return {
      ...role, model, effort, retry_model, retry_effort, max_steps,
      instances: routing.id === id ? routing.instances || 1 : 1,
      complexity: id === 'senior' ? [4, 5] : [1, 2, 3, 4, 5],
    }
  })
  return { ...base, workers, team_instructions: template.instructions }
}

export function toolSetName(worker) {
  if (!worker.tools?.length) return 'default'
  return Object.keys(toolSets).find(k => toolSets[k].length === worker.tools.length &&
    toolSets[k].every(t => worker.tools.includes(t))) || 'custom'
}

// Mirror WorkerConfig.Access for unsaved edits, including project restrictions.
export function workerAccess(worker, permissions) {
  const tools = worker.tools
  if (permissions.write !== 'deny' && (!tools?.length || tools.includes('write_file') || tools.includes('edit_file'))) return 'Edit'
  if (permissions.shell !== 'deny' && (!tools?.length || tools.includes('run_check') || tools.includes('shell'))) return 'Verify'
  return 'Inspect'
}
