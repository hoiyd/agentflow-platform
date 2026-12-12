import type { components } from "./api-contract.gen";

export type CompletionContractInput = components["schemas"]["CompletionContractInput"];
export type VerificationFailureAction = CompletionContractInput["policy"]["on_exhausted"];
export type VerifierTypeInput = components["schemas"]["VerifierType"];
export type VerifierSpecInput = Pick<components["schemas"]["VerifierSpecInput"], "id" | "type" | "config"> & { required: true };

const defaults = {
  enabled: false,
  answerRelevance: {
    enabled: false,
    minimumScore: 0.65,
    minimumAnswerCharacters: 20
  },
  groundedAnswer: {
    enabled: false,
    minimumClaimSupport: 0.5,
    noAnswerPhrases: "insufficient evidence\nnot enough evidence\n证据不足\n无法从现有资料"
  },
  textConstraints: {
    enabled: true,
    minimumCharacters: 120,
    maximumCharacters: 0,
    minimumWords: 0,
    maximumWords: 0,
    requiredPhrases: "",
    forbiddenPhrases: "",
    requiredHeadings: "",
    caseSensitive: false
  },
  citation: {
    enabled: false,
    minimumCitations: 2,
    minimumUniqueSources: 1,
    requireHTTPS: true,
    allowedHosts: "",
    blockedHosts: ""
  },
  jsonSchema: {
    enabled: false,
    schema: `{
  "type": "object",
  "additionalProperties": true
}`
  },
  http: {
    enabled: false,
    method: "GET" as "GET" | "HEAD",
    url: "http://localhost:8080/health",
    expectedStatus: 200
  },
  maxAttempts: 2,
  onExhausted: "waiting_for_user" as VerificationFailureAction
};

export type CompletionVerificationSettings = typeof defaults & {
  jsonSchema: { outputMode?: "verify_only" | components["schemas"]["StructuredOutputConfig"]["mode"] };
};
export const DEFAULT_COMPLETION_VERIFICATION: CompletionVerificationSettings = defaults;
export type AnswerRelevanceSettings = typeof defaults.answerRelevance;
export type GroundedAnswerSettings = typeof defaults.groundedAnswer;
export type TextConstraintsSettings = typeof defaults.textConstraints;
export type CitationSettings = typeof defaults.citation;
export type JSONSchemaSettings = CompletionVerificationSettings["jsonSchema"];
export type HTTPVerifierSettings = typeof defaults.http;

// Declaration order is also the order in the submitted contract.
export const VERIFIERS = [
  {
    type: "answer_relevance", id: "answer-relevance", key: "answerRelevance",
    config: ({ answerRelevance: s }) => ({
      minimum_score: s.minimumScore, minimum_answer_characters: s.minimumAnswerCharacters
    })
  },
  {
    type: "grounded_answer", id: "grounded-answer", key: "groundedAnswer",
    config: ({ groundedAnswer: s }) => ({
      minimum_claim_support: s.minimumClaimSupport, no_answer_phrases: lines(s.noAnswerPhrases)
    })
  },
  {
    type: "text_constraints", id: "response-text", key: "textConstraints",
    config: ({ textConstraints: s }) => compactConfig({
      min_characters: s.minimumCharacters, max_characters: s.maximumCharacters,
      min_words: s.minimumWords, max_words: s.maximumWords,
      required_phrases: lines(s.requiredPhrases), forbidden_phrases: lines(s.forbiddenPhrases),
      required_headings: lines(s.requiredHeadings), case_sensitive: s.caseSensitive
    })
  },
  {
    type: "citation", id: "source-policy", key: "citation",
    config: ({ citation: s }) => compactConfig({
      min_citations: s.minimumCitations, min_unique_hosts: s.minimumUniqueSources, require_https: s.requireHTTPS,
      allowed_hosts: lines(s.allowedHosts), blocked_hosts: lines(s.blockedHosts)
    })
  },
  {
    type: "json_schema", id: "response-schema", key: "jsonSchema",
    config: ({ jsonSchema }) => ({ schema: parseJSONObject(jsonSchema.schema) })
  },
  {
    type: "http", id: "http-check", key: "http",
    config: ({ http }) => ({ method: http.method, url: http.url.trim(), expected_status: http.expectedStatus })
  }
] as const satisfies readonly {
  type: VerifierTypeInput;
  id: string;
  key: keyof CompletionVerificationSettings;
  config: (settings: CompletionVerificationSettings) => VerifierSpecInput["config"];
}[];

export function buildCompletionContract(
  settings: CompletionVerificationSettings
): CompletionContractInput | undefined {
  if (!settings.enabled) {
    return undefined;
  }

  const normalized = normalizeCompletionVerification(settings);
  const errors = validateCompletionVerification(normalized);
  if (errors.length > 0) {
    throw new Error(errors[0]);
  }

  const verifiers: VerifierSpecInput[] = [];
  for (const { type, id, key, config } of VERIFIERS) {
    if (normalized[key].enabled) verifiers.push({ id, type, required: true, config: config(normalized) });
  }

  return {
    subject_type: "run_output",
    verifiers,
    ...(normalized.jsonSchema.enabled && normalized.jsonSchema.outputMode && normalized.jsonSchema.outputMode !== "verify_only"
      ? { output: { mode: normalized.jsonSchema.outputMode, verifier_id: "response-schema" } } : {}),
    policy: {
      mode: "all_must_pass",
      max_attempts: normalized.maxAttempts,
      on_exhausted: normalized.onExhausted
    }
  };
}

export function normalizeCompletionVerification(
  settings: CompletionVerificationSettings
): CompletionVerificationSettings {
  return {
    ...settings,
    answerRelevance: {
      ...settings.answerRelevance,
      minimumScore: clampNumber(settings.answerRelevance.minimumScore, 0.05, 1),
      minimumAnswerCharacters: clampInteger(settings.answerRelevance.minimumAnswerCharacters, 1, 100_000)
    },
    groundedAnswer: {
      ...settings.groundedAnswer,
      minimumClaimSupport: clampNumber(settings.groundedAnswer.minimumClaimSupport, 0.1, 1)
    },
    textConstraints: {
      ...settings.textConstraints,
      minimumCharacters: clampInteger(settings.textConstraints.minimumCharacters, 0, 100_000),
      maximumCharacters: clampInteger(settings.textConstraints.maximumCharacters, 0, 100_000),
      minimumWords: clampInteger(settings.textConstraints.minimumWords, 0, 100_000),
      maximumWords: clampInteger(settings.textConstraints.maximumWords, 0, 100_000)
    },
    citation: {
      ...settings.citation,
      minimumCitations: clampInteger(settings.citation.minimumCitations, 1, 100),
      minimumUniqueSources: clampInteger(settings.citation.minimumUniqueSources, 0, 100)
    },
    jsonSchema: { ...settings.jsonSchema },
    http: {
      ...settings.http,
      expectedStatus: clampInteger(settings.http.expectedStatus, 100, 599)
    },
    maxAttempts: clampInteger(settings.maxAttempts, 1, 5)
  };
}

export function validateCompletionVerification(settings: CompletionVerificationSettings): string[] {
  if (!settings.enabled) {
    return [];
  }

  const errors: string[] = [];
  if (enabledVerifierCount(settings) === 0) {
    errors.push("Enable at least one verifier.");
  }

  const text = settings.textConstraints;
  if (text.enabled) {
    const hasConstraint =
      text.minimumCharacters > 0 ||
      text.maximumCharacters > 0 ||
      text.minimumWords > 0 ||
      text.maximumWords > 0 ||
      lines(text.requiredPhrases).length > 0 ||
      lines(text.forbiddenPhrases).length > 0 ||
      lines(text.requiredHeadings).length > 0;
    if (!hasConstraint) {
      errors.push("Text constraints require at least one limit, phrase, or heading.");
    }
    if (text.maximumCharacters > 0 && text.minimumCharacters > text.maximumCharacters) {
      errors.push("Minimum characters cannot exceed maximum characters.");
    }
    if (text.maximumWords > 0 && text.minimumWords > text.maximumWords) {
      errors.push("Minimum words cannot exceed maximum words.");
    }
  }

  if (settings.jsonSchema.enabled) {
    try {
      parseJSONObject(settings.jsonSchema.schema);
    } catch (error) {
      errors.push(error instanceof Error ? error.message : "JSON Schema must be a valid JSON object.");
    }
  }

  if (settings.groundedAnswer.enabled && lines(settings.groundedAnswer.noAnswerPhrases).length === 0) {
    errors.push("Grounded answer requires at least one insufficient-evidence phrase.");
  }

  if (settings.citation.enabled) {
    const allowedHosts = normalizedHostInputs(settings.citation.allowedHosts, errors);
    const blockedHosts = normalizedHostInputs(settings.citation.blockedHosts, errors);
    const overlap = allowedHosts.find((host) => blockedHosts.includes(host));
    if (overlap) {
      errors.push(`Citation host cannot be both allowed and blocked: ${overlap}.`);
    }
  }

  if (settings.http.enabled) {
    try {
      const parsed = new URL(settings.http.url.trim());
      if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
        errors.push("HTTP verifier URL must use http or https.");
      }
      if (parsed.username || parsed.password) {
        errors.push("HTTP verifier URL cannot contain credentials.");
      }
    } catch {
      errors.push("HTTP verifier requires an absolute URL.");
    }
  }


  return errors;
}

export function enabledVerifierCount(settings: CompletionVerificationSettings): number {
  return VERIFIERS.filter(({ key }) => settings[key].enabled).length;
}

function clampNumber(value: number, minimum: number, maximum: number): number {
  if (!Number.isFinite(value)) return minimum;
  return Math.min(maximum, Math.max(minimum, value));
}

function parseJSONObject(value: string): Record<string, unknown> {
  let parsed: unknown;
  try {
    parsed = JSON.parse(value);
  } catch {
    throw new Error("JSON Schema must be valid JSON.");
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error("JSON Schema must be a JSON object.");
  }
  return parsed as Record<string, unknown>;
}

function compactConfig(config: Record<string, unknown>): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(config).filter(([, value]) => {
      if (value === 0 || value === false || value === "") return false;
      if (Array.isArray(value) && value.length === 0) return false;
      return true;
    })
  );
}

function lines(value: string): string[] {
  return [...new Set(value.split("\n").map((item) => item.trim()).filter(Boolean))];
}

function normalizedHostInputs(value: string, errors: string[]): string[] {
  return lines(value).map((item) => {
    const host = item.toLowerCase().replace(/\.$/, "");
    if (!host || /[/:@?#]/.test(host)) {
      errors.push(`Citation host must not include a scheme, port, or path: ${item}.`);
    }
    return host;
  });
}

function clampInteger(value: number, minimum: number, maximum: number): number {
  return Number.isFinite(value) ? Math.min(maximum, Math.max(minimum, Math.round(value))) : minimum;
}
