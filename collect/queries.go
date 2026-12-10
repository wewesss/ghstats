package collect

import "time"

const repoFields = `
        id
        nameWithOwner
        owner { login }
        isPrivate
        isFork
        isArchived
        stargazerCount
        forkCount
        viewerPermission
        defaultBranchRef { name }
        languages(first: 100, orderBy: {field: SIZE, direction: DESC}) {
          totalCount
          edges { size node { name } }
        }
        releases(first: 20, orderBy: {field: CREATED_AT, direction: DESC}) {
          pageInfo { hasNextPage endCursor }
          nodes {
            tagName
            publishedAt
            releaseAssets(first: 100) { nodes { name downloadCount } }
          }
        }`

const reposQuery = `query($cursor: String, $aff: [RepositoryAffiliation]) {
  viewer {
    login
    followers { totalCount }
    following { totalCount }
    repositories(first: 50, after: $cursor, ownerAffiliations: $aff, orderBy: {field: NAME, direction: ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {` + repoFields + `
      }
    }
  }
  rateLimit { remaining resetAt }
}`

const orgsQuery = `query($cursor: String) {
  viewer {
    organizations(first: 100, after: $cursor) {
      pageInfo { hasNextPage endCursor }
      nodes { login }
    }
  }
}`

const orgReposQuery = `query($login: String!, $cursor: String) {
  organization(login: $login) {
    repositories(first: 50, after: $cursor, orderBy: {field: NAME, direction: ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {` + repoFields + `
      }
    }
  }
  rateLimit { remaining resetAt }
}`

type orgsResponse struct {
	Viewer struct {
		Organizations struct {
			PageInfo pageInfo `json:"pageInfo"`
			Nodes    []struct {
				Login string `json:"login"`
			} `json:"nodes"`
		} `json:"organizations"`
	} `json:"viewer"`
}

type orgReposResponse struct {
	Organization *struct {
		Repositories struct {
			PageInfo pageInfo  `json:"pageInfo"`
			Nodes    []apiRepo `json:"nodes"`
		} `json:"repositories"`
	} `json:"organization"`
	RateLimit *struct {
		Remaining int       `json:"remaining"`
		ResetAt   time.Time `json:"resetAt"`
	} `json:"rateLimit"`
}

const releasesQuery = `query($id: ID!, $cursor: String) {
  node(id: $id) {
    ... on Repository {
      releases(first: 50, after: $cursor, orderBy: {field: CREATED_AT, direction: DESC}) {
        pageInfo { hasNextPage endCursor }
        nodes {
          tagName
          publishedAt
          releaseAssets(first: 100) { nodes { name downloadCount } }
        }
      }
    }
  }
}`

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type reposResponse struct {
	Viewer struct {
		Login     string `json:"login"`
		Followers struct {
			TotalCount int `json:"totalCount"`
		} `json:"followers"`
		Following struct {
			TotalCount int `json:"totalCount"`
		} `json:"following"`
		Repositories struct {
			PageInfo pageInfo  `json:"pageInfo"`
			Nodes    []apiRepo `json:"nodes"`
		} `json:"repositories"`
	} `json:"viewer"`
	RateLimit *struct {
		Remaining int       `json:"remaining"`
		ResetAt   time.Time `json:"resetAt"`
	} `json:"rateLimit"`
}

type apiRepo struct {
	ID            string `json:"id"`
	NameWithOwner string `json:"nameWithOwner"`
	Owner         struct {
		Login string `json:"login"`
	} `json:"owner"`
	IsPrivate        bool   `json:"isPrivate"`
	IsFork           bool   `json:"isFork"`
	IsArchived       bool   `json:"isArchived"`
	StargazerCount   int    `json:"stargazerCount"`
	ForkCount        int    `json:"forkCount"`
	ViewerPermission string `json:"viewerPermission"`
	DefaultBranchRef *struct {
		Name string `json:"name"`
	} `json:"defaultBranchRef"`
	Languages struct {
		Edges []struct {
			Size int64 `json:"size"`
			Node struct {
				Name string `json:"name"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"languages"`
	Releases apiReleases `json:"releases"`
}

type apiReleases struct {
	PageInfo pageInfo     `json:"pageInfo"`
	Nodes    []apiRelease `json:"nodes"`
}

type apiRelease struct {
	TagName       string     `json:"tagName"`
	PublishedAt   *time.Time `json:"publishedAt"`
	ReleaseAssets struct {
		Nodes []struct {
			Name          string `json:"name"`
			DownloadCount int64  `json:"downloadCount"`
		} `json:"nodes"`
	} `json:"releaseAssets"`
}

type releasesResponse struct {
	Node *struct {
		Releases apiReleases `json:"releases"`
	} `json:"node"`
}
