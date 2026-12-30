package db

// maintenanceURLHostJoin extracts the normalized URL host as url_host.host.
// Automatic maintenance jobs are submitted as URL scopes, so the host must be
// derived exactly the way scanURLHost does before company scope authorization
// is checked.
const maintenanceURLHostJoin = `
CROSS JOIN LATERAL (
    SELECT lower(
        CASE
            WHEN left(authority_part.authority, 1) = '['
                THEN btrim(split_part(authority_part.authority, ']', 1), '[')
            ELSE split_part(authority_part.authority, ':', 1)
        END
    ) AS host
    FROM (
        SELECT regexp_replace(
            split_part(
                split_part(
                    split_part(
                        split_part(a.url, '://', 2),
                        '/',
                        1
                    ),
                    '?',
                    1
                ),
                '#',
                1
            ),
            '^.*@',
            ''
        ) AS authority
    ) authority_part
) url_host`

// maintenanceValidHostFilter mirrors the host validation performed by
// ingest.URL when CreateScanJob normalizes a URL scope.
const maintenanceValidHostFilter = `
      AND (
          try_inet(rtrim(url_host.host, '.')) IS NOT NULL
          OR rtrim(url_host.host, '.') ~ '^[a-z0-9_.-]{1,253}$'
      )`

// maintenanceApprovedScopeFilter keeps a company's asset-maintenance pass
// within its operator-approved scope. It mirrors scopeCoveredByRules in
// db/scan_jobs.go: a company without any approved scope rule stays
// unrestricted, while a company with rules only matches approved domain or
// IP/CIDR entries.
const maintenanceApprovedScopeFilter = `
      AND (
          NOT EXISTS (
              SELECT 1
              FROM company_scope any_scope
              WHERE any_scope.company_id = a.company_id
                AND any_scope.approved_by_operator
          )
          OR EXISTS (
              SELECT 1
              FROM company_scope cs
              CROSS JOIN LATERAL (
                  SELECT lower(rtrim(
                      btrim(COALESCE(NULLIF(btrim(cs.domain), ''), cs.value)),
                      '.'
                  )) AS domain
              ) approved_rule
              WHERE cs.company_id = a.company_id
                AND cs.approved_by_operator
                AND (
                    (
                        approved_rule.domain <> ''
                        AND (
                            url_host.host = approved_rule.domain
                            OR right(url_host.host, char_length(approved_rule.domain) + 1) =
                                '.' || approved_rule.domain
                        )
                    )
                    OR (
                        cs.net IS NOT NULL
                        AND try_inet(url_host.host) IS NOT NULL
                        AND cs.net >>= try_inet(url_host.host)
                    )
                )
          )
      )`
