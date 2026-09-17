package repository_impl

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/repository"
	"golang.org/x/crypto/bcrypt"
)

// memoryUserRepository is an in-memory UserRepository for sample / local demo.
// Swap with a GORM implementation when database is available.
type memoryUserRepository struct {
	mu     sync.RWMutex
	users  map[uint]*entity.User
	byMail map[string]uint
	nextID uint
}

// NewUserRepository creates a UserRepository seeded with a demo account:
//
//	email:    demo@example.com
//	password: Demo@123
func NewUserRepository() repository.UserRepository {
	hash, err := bcrypt.GenerateFromPassword([]byte("Demo@123"), bcrypt.DefaultCost)
	if err != nil {
		panic("failed to hash seed password: " + err.Error())
	}

	now := time.Now().UTC()
	user := &entity.User{
		ID:           1,
		Email:        "demo@example.com",
		Username:     "demo",
		PasswordHash: string(hash),
		FirstName:    "Demo",
		LastName:     "User",
		IsActive:     true,
		IsVerified:   true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	return &memoryUserRepository{
		users:  map[uint]*entity.User{user.ID: user},
		byMail: map[string]uint{user.Email: user.ID},
		nextID: 2,
	}
}

func (r *memoryUserRepository) FindByEmail(_ context.Context, email string) (*entity.User, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	id, ok := r.byMail[email]
	if !ok {
		return nil, repository.ErrUserNotFound
	}
	return cloneUser(r.users[id]), nil
}

func (r *memoryUserRepository) FindByID(_ context.Context, id uint) (*entity.User, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	user, ok := r.users[id]
	if !ok {
		return nil, repository.ErrUserNotFound
	}
	return cloneUser(user), nil
}

func (r *memoryUserRepository) Create(_ context.Context, user *entity.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.byMail[user.Email]; exists {
		return errors.New("email already exists")
	}

	user.ID = r.nextID
	r.nextID++
	now := time.Now().UTC()
	user.CreatedAt = now
	user.UpdatedAt = now

	copied := cloneUser(user)
	r.users[copied.ID] = copied
	r.byMail[copied.Email] = copied.ID
	return nil
}

func cloneUser(u *entity.User) *entity.User {
	if u == nil {
		return nil
	}
	copied := *u
	return &copied
}
