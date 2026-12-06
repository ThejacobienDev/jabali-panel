package api

import (
	"context"
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/backup"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

var wordPressBackupID = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// The query selects an installation, never a path, database name, or owner.
func (h *meBackupHandler) wordPressManifestTarget(c *gin.Context, ctx context.Context, job *models.BackupJob, ownerID string, ids []string) *backup.WordPressProofTarget {
	if len(ids) != 1 || !wordPressBackupID.MatchString(ids[0]) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_wordpress_install_id"})
		return nil
	}
	if job.Kind != models.BackupJobKindAccountBackup || job.Content != models.BackupContentFull {
		c.JSON(http.StatusNotFound, gin.H{"error": "wordpress_backup_not_found"})
		return nil
	}
	unavailable := func() { c.JSON(http.StatusServiceUnavailable, gin.H{"error": "wordpress_backup_proof_unavailable"}) }
	notFound := func() { c.JSON(http.StatusNotFound, gin.H{"error": "wordpress_backup_not_found"}) }
	if h.cfg.AppInstalls == nil || h.cfg.Domains == nil || h.cfg.Databases == nil {
		unavailable()
		return nil
	}
	install, err := h.cfg.AppInstalls.FindByIDAndUserID(ctx, ids[0], ownerID)
	if err != nil && !isNotFound(err) {
		unavailable()
		return nil
	}
	if install == nil || install.ID != ids[0] || install.UserID != ownerID || install.AppType != "wordpress" ||
		install.Status != "ready" || install.DBID == nil || validateSubdirectory(install.Subdirectory) != nil {
		notFound()
		return nil
	}
	domain, err := h.cfg.Domains.FindByID(ctx, install.DomainID)
	if err != nil && !isNotFound(err) {
		unavailable()
		return nil
	}
	if domain == nil || domain.ID != install.DomainID || domain.UserID != ownerID || !domain.IsEnabled ||
		domain.WebDisabled || domain.IsQuotaSuspended || domain.OwnershipStatus != models.OwnershipVerified {
		notFound()
		return nil
	}
	database, err := h.cfg.Databases.FindByID(ctx, *install.DBID)
	if err != nil && !isNotFound(err) {
		unavailable()
		return nil
	}
	if database == nil || database.ID != *install.DBID || database.UserID != ownerID || database.Engine != "mariadb" {
		notFound()
		return nil
	}
	owner, err := h.cfg.Users.FindByID(ctx, ownerID)
	if err != nil || owner == nil || owner.ID != ownerID || owner.Username == nil || owner.IsAdmin || owner.Suspended {
		unavailable()
		return nil
	}
	return &backup.WordPressProofTarget{
		JobID: job.ID, UserID: ownerID, Username: *owner.Username, InstallID: install.ID,
		DomainID: domain.ID, Domain: domain.Name, DocRoot: domain.DocRoot, Subdirectory: install.Subdirectory,
		DatabaseID: database.ID, DatabaseName: database.Name,
	}
}
