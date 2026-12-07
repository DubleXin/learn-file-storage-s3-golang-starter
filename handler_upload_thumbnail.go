package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/bootdotdev/learn-file-storage-s3-golang-starter/internal/auth"
	"github.com/google/uuid"
)

func (cfg *apiConfig) handlerUploadThumbnail(w http.ResponseWriter, r *http.Request) {
	const maxMemoryPerFile = 10 << 20
	videoIDString := r.PathValue("videoID")
	videoID, err := uuid.Parse(videoIDString)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid ID", err)
		return
	}

	token, err := auth.GetBearerToken(r.Header)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't find JWT", err)
		return
	}

	userID, err := auth.ValidateJWT(token, cfg.jwtSecret)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't validate JWT", err)
		return
	}

	fmt.Println("uploading thumbnail for video", videoID, "by user", userID)

	r.ParseMultipartForm(maxMemoryPerFile)
	file, header, err := r.FormFile("thumbnail")
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}
	defer file.Close()
	contentType := header.Header.Get("Content-Type")

	if contentType == "" {
		respondWithError(w, http.StatusBadRequest, "Invalid Content-Type HHTP Header", fmt.Errorf(`Invalid Content-Type, expected non empty, but got: ""`))
		return
	}
	mediatype, _, err := mime.ParseMediaType(contentType)
	imgExtension := getImageExtension(mediatype)

	if imgExtension == "" {
		respondWithError(w, http.StatusBadRequest,
			`Invalid Content-Type HHTP Header, expected: "image/png" or "image/jpeg"`,
			fmt.Errorf(`Invalid Content-Type, expected: "image/png" or "image/jpeg", but got: %s`, mediatype))
		return
	}

	storedVideo, err := cfg.db.GetVideo(videoID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respondWithError(w, http.StatusNotFound, "Invalid video id, resource does not exist", err)
			return
		}
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	if storedVideo.UserID != userID {
		respondWithError(w,
			http.StatusUnauthorized,
			"Unauthorized", fmt.Errorf(`Unauthorized user, tried to access resource: sub: %s, userId: %s`, userID.String(), storedVideo.ID.String()))
		return
	}

	imgStoreKey := make([]byte, 32)
	rand.Read(imgStoreKey)
	imgFileName := hex.EncodeToString(imgStoreKey) + imgExtension
	imgPath := filepath.Join(cfg.assetsRoot, imgFileName)

	assetFile, err := os.Create(imgPath)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}
	_, err = io.Copy(assetFile, file)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to upload file", err)
		return
	}

	updatedVideo := storedVideo
	updatedVideo.UpdatedAt = time.Now()

	url := fmt.Sprintf(`http://localhost:%s/assets/%s`, cfg.port, imgFileName)
	updatedVideo.ThumbnailURL = &url

	err = cfg.db.UpdateVideo(updatedVideo)
	if err != nil {
		log.Printf(`Failed to put video resource.  Err: %s`, err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	respondWithJSON(w, http.StatusOK, updatedVideo)
}

func getImageExtension(mediaType string) string {
	switch mediaType {
	case `image/png`:
		return ".png"
	case `image/jpeg`:
		return ".jpg"
	default:
		return ""
	}
}
